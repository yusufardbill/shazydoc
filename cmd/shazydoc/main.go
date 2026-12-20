// Command shazydoc serves the Shazydoc web app.
//
//	shazydoc               start the server (PORT env, default 8080)
//	shazydoc healthcheck   exit 0 when /healthz answers (for Docker HEALTHCHECK)
//
// Accounts (M2), cloud sync (M3), workspaces and the read-only MCP server
// (M4) turn on when DATABASE_URL is set; see
// README for all env vars. Without it the server serves the local-first app
// only.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/yusufardbill/shazydoc/internal/auth"
	"github.com/yusufardbill/shazydoc/internal/db"
	"github.com/yusufardbill/shazydoc/internal/mcp"
	"github.com/yusufardbill/shazydoc/internal/notesync"
	"github.com/yusufardbill/shazydoc/internal/server"
	"github.com/yusufardbill/shazydoc/internal/workspace"
	"github.com/yusufardbill/shazydoc/web"
)

func port() string {
	if p := os.Getenv("PORT"); p != "" {
		return p
	}
	return "8080"
}

func healthcheck() int {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1:" + port() + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// swappable lets the API switch from "disabled" to the account service once
// the database is ready, without restarting the server.
type swappable struct{ h atomic.Pointer[http.Handler] }

func (s *swappable) set(h http.Handler) { s.h.Store(&h) }

func (s *swappable) ServeHTTP(w http.ResponseWriter, r *http.Request) { (*s.h.Load()).ServeHTTP(w, r) }

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	api := &swappable{}
	api.set(auth.Disabled())
	if dbURL := os.Getenv("DATABASE_URL"); dbURL != "" {
		cfg, err := auth.FromEnv(os.Getenv, port())
		if err != nil {
			log.Error("account config", "err", err)
			os.Exit(1)
		}
		go startAccounts(ctx, log, dbURL, cfg, api)
	} else {
		log.Info("DATABASE_URL is not set: accounts are off, local mode only")
	}

	h, err := server.New(web.FS, api)
	if err != nil {
		log.Error("load assets", "err", err)
		os.Exit(1)
	}
	srv := &http.Server{
		Addr:              ":" + port(),
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second, // sync pushes can carry a few MB from a phone
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		log.Info("listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("serve", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

// startAccounts connects and migrates, retrying until the database answers.
// Until then the app keeps serving in local mode.
func startAccounts(ctx context.Context, log *slog.Logger, dbURL string, cfg auth.Config, api *swappable) {
	for {
		pool, err := db.Open(ctx, dbURL)
		if err == nil {
			var applied []string
			if applied, err = db.Migrate(ctx, pool); err == nil {
				if len(applied) > 0 {
					log.Info("migrations applied", "names", applied)
				}
				svc := auth.New(cfg, pool, nil, log)
				id, canSync := identify(svc), syncEntitlement()
				api.set(apiMux(svc,
					notesync.New(pool, id, canSync, log),
					workspace.New(pool, workspace.Config{
						Auth: id, CanSync: canSync, TeamAllowed: teamAllowed(),
						Mail: svc.SendMail, PublicURL: cfg.PublicURL, Log: log,
					}),
					mcp.New(pool, mcp.Config{
						Auth: id, CanSync: canSync, ClientIP: svc.ClientIP, PublicURL: cfg.PublicURL, Log: log,
					})))
				go svc.RunCleanup(ctx)
				logAccountMode(log, cfg)
				return
			}
			pool.Close()
		}
		log.Error("database not ready, accounts stay off; retrying in 10s", "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

// apiMux sends /api/sync/ to cloud sync and everything else to accounts.
func apiMux(accounts, notes, workspaces, ai http.Handler) http.Handler {
	m := http.NewServeMux()
	m.Handle("/api/sync/", notes)
	m.Handle("/api/workspaces", workspaces)
	m.Handle("/api/workspaces/", workspaces)
	m.Handle("/api/invites/", workspaces)
	m.Handle("/api/mcp/", ai)
	m.Handle("/mcp", ai)
	m.Handle("/", accounts)
	return m
}

func identify(svc *auth.Service) notesync.Authenticator {
	return func(w http.ResponseWriter, r *http.Request, mutation bool) (notesync.Identity, bool) {
		u, ok := svc.Identify(w, r, mutation)
		return notesync.Identity{UserID: u.ID, Email: u.Email}, ok
	}
}

// syncEntitlement decides who gets cloud sync until billing (M5) exists:
// every signed-in account, or only the emails in SYNC_ALLOWED_EMAILS.
func syncEntitlement() notesync.Entitlement {
	var emails []string
	if v := os.Getenv("SYNC_ALLOWED_EMAILS"); v != "" {
		emails = strings.Split(v, ",")
	}
	return notesync.AllowEmails(emails)
}

// teamAllowed decides who may create shared (Pro Team) workspaces until
// billing (M5) exists: every account with sync, or only the emails in
// TEAM_ALLOWED_EMAILS.
func teamAllowed() func(notesync.Identity) bool {
	allowed := map[string]bool{}
	for _, e := range strings.Split(os.Getenv("TEAM_ALLOWED_EMAILS"), ",") {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			allowed[e] = true
		}
	}
	return func(id notesync.Identity) bool {
		return len(allowed) == 0 || allowed[strings.ToLower(id.Email)]
	}
}

func logAccountMode(log *slog.Logger, cfg auth.Config) {
	log.Info("accounts on", "public_url", cfg.PublicURL, "google", cfg.GoogleEnabled(), "smtp", cfg.SMTP.Host != "",
		"sync", map[bool]string{true: "every signed-in account", false: "SYNC_ALLOWED_EMAILS only"}[os.Getenv("SYNC_ALLOWED_EMAILS") == ""],
		"team_workspaces", map[bool]string{true: "every account with sync", false: "TEAM_ALLOWED_EMAILS only"}[os.Getenv("TEAM_ALLOWED_EMAILS") == ""])
	if cfg.SMTP.Host == "" {
		log.Warn("SMTP_HOST is not set: sign-in links are written to this log instead of emailed (dev only)")
	}
	if !strings.HasPrefix(cfg.PublicURL, "https://") && !strings.Contains(cfg.PublicURL, "://localhost") {
		log.Warn("PUBLIC_URL is not https; session cookies need HTTPS outside localhost")
	}
}
