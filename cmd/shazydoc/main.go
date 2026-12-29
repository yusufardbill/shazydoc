// Command shazydoc serves the Shazydoc web app.
//
//	shazydoc               start the server (PORT env, default 8080)
//	shazydoc healthcheck   exit 0 when /healthz answers (for Docker HEALTHCHECK)
//	shazydoc plan ...      grant, end or list an account's plan (needs DATABASE_URL)
//
// Accounts (M2), cloud sync (M3), workspaces and the personal MCP server
// (M4), plans and share links (M5, M6) turn on when DATABASE_URL is set; see
// docs/self-hosting.md for all env vars. Without it the server serves the local-first app
// only.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/account"
	"github.com/yusufardbill/shazydoc/internal/admin"
	"github.com/yusufardbill/shazydoc/internal/aidocs"
	"github.com/yusufardbill/shazydoc/internal/auth"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/db"
	"github.com/yusufardbill/shazydoc/internal/events"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/mcp"
	"github.com/yusufardbill/shazydoc/internal/notesync"
	"github.com/yusufardbill/shazydoc/internal/publish"
	"github.com/yusufardbill/shazydoc/internal/server"
	"github.com/yusufardbill/shazydoc/internal/share"
	"github.com/yusufardbill/shazydoc/internal/workspace"
	"github.com/yusufardbill/shazydoc/web"
)

// publicURL is PUBLIC_URL when it looks like an origin, else "" (local
// mode), for link preview tags. Accounts check it strictly on their own.
func publicURL() string {
	u := strings.TrimRight(os.Getenv("PUBLIC_URL"), "/")
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return ""
	}
	return u
}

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
	if len(os.Args) > 1 && (os.Args[1] == "pull" || os.Args[1] == "propose" || os.Args[1] == "pack") {
		os.Exit(cliCommand(os.Args[1], os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "plan" {
		os.Exit(planCommand(os.Args[2:], os.Stdout, os.Stderr))
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	contact, err := auth.ContactURL(os.Getenv("ADMIN_CONTACT_URL"))
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	api := &swappable{}
	api.set(auth.Disabled(contact))
	if dbURL := os.Getenv("DATABASE_URL"); dbURL != "" {
		cfg, err := auth.FromEnv(os.Getenv, port())
		if err != nil {
			log.Error("account config", "err", err)
			os.Exit(1)
		}
		cfg.AdminContact = contact
		go startAccounts(ctx, log, dbURL, cfg, api)
	} else {
		log.Info("DATABASE_URL is not set: accounts are off, local mode only")
	}

	h, err := server.New(web.FS, api)
	if err != nil {
		log.Error("load assets", "err", err)
		os.Exit(1)
	}
	// The Privacy and Terms pages name LEGAL_CONTACT_URL, or the admin contact.
	legal, err := auth.ContactURL(os.Getenv("LEGAL_CONTACT_URL"))
	if err != nil {
		log.Error("config", "err", "LEGAL_CONTACT_URL must be an https:// or mailto: address")
		os.Exit(1)
	}
	if legal == "" {
		legal = contact
	}
	h.SetContact(legal)
	// Link previews (WhatsApp, Slack, X) need absolute URLs.
	h.SetPublicURL(publicURL())
	// MEDAMA_URL turns on cookieless analytics on the public pages.
	medama, err := server.AnalyticsURL(os.Getenv("MEDAMA_URL"))
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	if medama != "" {
		h.SetAnalytics(medama)
		log.Info("analytics on", "medama", medama)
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
			if err = migrate(ctx, log, pool); err == nil {
				plans := billing.New(pool, planFallback())
				svc := auth.New(cfg, pool, nil, log)
				svc.SetDeviceLimit(func(ctx context.Context, userID, email string) (int, error) {
					return plans.DeviceLimit(ctx, identity.Identity{UserID: userID, Email: email})
				})
				id := identify(svc)
				page, perr := web.FS.ReadFile("share.html")
				page = bytes.ReplaceAll(page, []byte("__PUBLIC_URL__"), []byte(html.EscapeString(cfg.PublicURL)))
				if perr != nil {
					log.Error("load share page", "err", perr)
					os.Exit(1)
				}
				ai, aiStore := aidocs.New(pool, aidocs.Config{Auth: id, ClientIP: svc.ClientIP, Log: log})
				hub := events.NewHub()
				mcpH := mcp.New(pool, mcp.Config{
					Auth: id, Quota: plans.QuotaFor, ClientIP: svc.ClientIP, PublicURL: cfg.PublicURL, Log: log,
					AI: aiStore, Browser: browser(svc), RememberNext: auth.SetNext, GoogleSignIn: svc.CanSignIn(),
					OnPersonalQueue: func(userID string) {
						hub.Send([]string{userID}, events.Event{Type: "review", Workspace: "personal"})
					},
				})
				aiStore.OnQueueChange(events.ReviewChanged(pool, hub, log))
				api.set(apiMux(svc, routes{
					ai:    ai,
					notes: notesync.New(pool, id, plans.QuotaFor, log),
					workspaces: workspace.New(pool, workspace.Config{
						Auth: id, CanSync: plans.CanSync, TeamPlan: plans.TeamPlan,
						Mail: svc.SendMail, PublicURL: cfg.PublicURL, Log: log,
					}),
					mcp:     mcpH,
					billing: plans.Handler(id, log),
					shares: share.New(pool, share.Config{
						Auth: id, CanShare: plans.CanShare, ClientIP: svc.ClientIP, PublicURL: cfg.PublicURL,
						Page: page, ReportURL: cfg.AdminContact, Log: log,
					}),
					publish: publish.New(pool, publish.Config{
						Auth: id, CanPublish: plans.CanShare, ClientIP: svc.ClientIP, PublicURL: cfg.PublicURL, Log: log,
					}),
					account: account.New(pool, account.Config{Auth: id, ClearSession: auth.ClearSession, Log: log}),
					events:  events.Handler(hub, id),
					admin:   admin.New(pool, admin.Config{Auth: id, Admins: billing.ParseEmails(os.Getenv("ADMIN_EMAILS")), Plans: plans, Log: log}),
				}))
				go svc.RunCleanup(ctx)
				go mcpH.RunCleanup(ctx)
				go plans.RunReconcile(ctx, log, time.Hour)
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

// migrate applies migrations, as MIGRATE_DATABASE_URL's role when set (so
// the app's own role can stay without DDL rights).
func migrate(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool) error {
	mpool := pool
	if u := os.Getenv("MIGRATE_DATABASE_URL"); u != "" {
		p, err := db.Open(ctx, u)
		if err != nil {
			return fmt.Errorf("MIGRATE_DATABASE_URL: %w", err)
		}
		defer p.Close()
		mpool = p
	}
	applied, err := db.Migrate(ctx, mpool)
	if len(applied) > 0 {
		log.Info("migrations applied", "names", applied)
	}
	return err
}

type routes struct {
	notes, workspaces, mcp, billing, shares, publish, account, ai, admin, events http.Handler
}

// apiMux sends each API area to its handler and everything else to accounts.
func apiMux(accounts http.Handler, r routes) http.Handler {
	m := http.NewServeMux()
	m.Handle("/api/sync/", r.notes)
	m.Handle("/api/workspaces", r.workspaces)
	m.Handle("/api/workspaces/", r.workspaces)
	m.Handle("/api/invites/", r.workspaces)
	m.Handle("/api/mcp/", r.mcp)
	m.Handle("/mcp", r.mcp)
	m.Handle("/mcp/", r.mcp)
	// OAuth for /mcp: metadata, sign-in and consent, token, registration.
	m.Handle("/.well-known/oauth-protected-resource", r.mcp)
	m.Handle("/.well-known/oauth-protected-resource/", r.mcp)
	m.Handle("/.well-known/oauth-authorization-server", r.mcp)
	m.Handle("/oauth/", r.mcp)
	m.Handle("/api/review/", r.ai)
	m.Handle("/api/ai/", r.ai)
	m.Handle("/feed", r.ai)
	m.Handle("/feed/", r.ai)
	m.Handle("/api/billing/", r.billing)
	m.Handle("/api/shares", r.shares)
	m.Handle("/api/shares/", r.shares)
	m.Handle("/api/p/", r.shares)
	m.Handle("/p/", r.shares)
	m.Handle("/api/sites", r.publish)
	m.Handle("/api/sites/", r.publish)
	m.Handle("/api/content/", r.publish)
	m.Handle("/api/account", r.account)
	m.Handle("/api/account/", r.account)
	m.Handle("/api/admin/", r.admin)
	m.Handle("/api/events", r.events)
	m.Handle("/", accounts)
	return m
}

// browser is the signed-in browser for server-rendered pages (OAuth).
func browser(svc *auth.Service) identity.BrowserSession {
	return func(r *http.Request) (identity.Browser, bool, error) {
		sess, ok, err := svc.CurrentSession(r)
		if !ok || err != nil {
			return identity.Browser{}, false, err
		}
		return identity.Browser{Identity: identity.Identity{UserID: sess.ID, Email: sess.Email}, CSRF: sess.CSRF, Pending: sess.Pending()}, true, nil
	}
}

func identify(svc *auth.Service) notesync.Authenticator {
	return func(w http.ResponseWriter, r *http.Request, mutation bool) (notesync.Identity, bool) {
		u, ok := svc.Identify(w, r, mutation)
		return notesync.Identity{UserID: u.ID, Email: u.Email}, ok
	}
}

// planFallback is who gets a plan without a subscription record: the env
// allowlists from before M5 (an empty list means every account), or nobody
// beyond the lists when REQUIRE_PLAN=true.
func planFallback() billing.Fallback {
	return billing.Fallback{
		RequirePlan: os.Getenv("REQUIRE_PLAN") == "true",
		Sync:        billing.ParseEmails(os.Getenv("SYNC_ALLOWED_EMAILS")),
		Team:        billing.ParseEmails(os.Getenv("TEAM_ALLOWED_EMAILS")),
	}
}

func logAccountMode(log *slog.Logger, cfg auth.Config) {
	log.Info("accounts on", "public_url", cfg.PublicURL, "google", cfg.GoogleEnabled(), "smtp", cfg.SMTP.Host != "",
		"plans_without_subscription", fallbackMode(planFallback()), "admin_contact", cfg.AdminContact != "",
		"admins", len(billing.ParseEmails(os.Getenv("ADMIN_EMAILS"))))
	if cfg.SMTP.Host == "" {
		log.Warn("SMTP_HOST is not set: workspace invites aren't emailed (the invited person still sees them under Account after signing in)")
	}
	if !cfg.GoogleEnabled() {
		log.Warn("GOOGLE_CLIENT_ID is not set: nobody can sign in, except on localhost with a binary built with -tags devlogin")
	}
	if !strings.HasPrefix(cfg.PublicURL, "https://") && !strings.Contains(cfg.PublicURL, "://localhost") {
		log.Warn("PUBLIC_URL is not https; session cookies need HTTPS outside localhost")
	}
}

func fallbackMode(f billing.Fallback) string {
	switch {
	case f.RequirePlan && len(f.Sync) == 0 && len(f.Team) == 0:
		return "none (REQUIRE_PLAN=true)"
	case f.RequirePlan:
		return "SYNC_ALLOWED_EMAILS and TEAM_ALLOWED_EMAILS only"
	case len(f.Sync) == 0 && len(f.Team) == 0:
		return "every account gets Pro Team (set REQUIRE_PLAN=true to stop this)"
	default:
		return "allowlists (an empty list means every account)"
	}
}
