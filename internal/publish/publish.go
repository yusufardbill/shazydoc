// Package publish puts a user's personal notes on their own website. The
// user adds a site and gives its read-only token to the site's build, which
// reads the articles from /api/content/v1/ and makes its own pages.
//
// An article is a copy taken when the owner publishes, so an edit (by the
// owner or an AI tool) never reaches the site on its own. Nothing here is
// reachable with an MCP token. The server hands out Markdown, never markup.
package publish

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

// Limits.
const (
	MaxSites    = 5   // per account
	MaxArticles = 500 // per site
	maxSiteName = 60
	maxSlug     = 100
	maxDesc     = 300
)

// Config wires the handler to the rest of the app.
type Config struct {
	Auth identity.Authenticator
	// CanPublish reports whether an account's plan includes publishing.
	CanPublish func(ctx context.Context, id identity.Identity) (bool, error)
	// ClientIP is the caller's IP for rate limits (proxy-aware).
	ClientIP func(r *http.Request) string
	// PublicURL is the app's origin, for the addresses in API answers.
	PublicURL string
	// HookClient calls deploy hooks; nil uses one that only reaches public
	// addresses. Tests set their own.
	HookClient *http.Client
	Log        *slog.Logger
}

// Handler serves /api/sites (the app) and /api/content/v1/ (sites).
type Handler struct {
	cfg       Config
	db        *pgxpool.Pool
	mux       *http.ServeMux
	readRL    *ratelimit.Limiter
	writeRL   *ratelimit.Limiter
	contentRL *ratelimit.Limiter // per site
	ipRL      *ratelimit.Limiter // failed tokens, per IP
	now       func() time.Time
}

// New builds the handler.
func New(pool *pgxpool.Pool, cfg Config) *Handler {
	if cfg.ClientIP == nil {
		cfg.ClientIP = func(r *http.Request) string { return r.RemoteAddr }
	}
	if cfg.HookClient == nil {
		cfg.HookClient = hookClient()
	}
	h := &Handler{
		cfg: cfg, db: pool, mux: http.NewServeMux(),
		readRL:    ratelimit.New(120, time.Minute),
		writeRL:   ratelimit.New(30, time.Minute),
		contentRL: ratelimit.New(1200, time.Minute),
		ipRL:      ratelimit.New(30, time.Minute),
		now:       time.Now,
	}
	m := h.mux
	m.HandleFunc("GET /api/sites", h.handleListSites)
	m.HandleFunc("POST /api/sites", h.handleCreateSite)
	m.HandleFunc("PATCH /api/sites/{id}", h.handleUpdateSite)
	m.HandleFunc("DELETE /api/sites/{id}", h.handleDeleteSite)
	m.HandleFunc("POST /api/sites/{id}/token", h.handleRotateToken)
	m.HandleFunc("POST /api/sites/{id}/deploy", h.handleDeploy)
	m.HandleFunc("PUT /api/sites/{id}/articles/{note}", h.handlePublish)
	m.HandleFunc("DELETE /api/sites/{id}/articles/{note}", h.handleUnpublish)
	m.HandleFunc("GET /api/content/v1/articles", h.handleArticles)
	m.HandleFunc("GET /api/content/v1/articles/{slug}", h.handleArticle)
	m.HandleFunc("GET /api/content/v1/images/{id}", h.handleImage)
	notFound := func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") }
	m.HandleFunc("/api/sites/", notFound)
	m.HandleFunc("/api/content/", notFound)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (h *Handler) fail(w http.ResponseWriter, what string, err error) {
	h.cfg.Log.Error(what, "err", err)
	jsonError(w, http.StatusInternalServerError, "something went wrong")
}

func tooMany(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
}

// userError is a refusal with a message for the user.
type userError struct {
	status int
	msg    string
}

func (e userError) Error() string { return e.msg }

var (
	errNoSite   = userError{http.StatusNotFound, "This site doesn't exist anymore."}
	errPlan     = userError{http.StatusForbidden, "Publishing to your own site is part of the Pro plans."}
	errMaxSites = userError{http.StatusConflict, "You can have up to " + strconv.Itoa(MaxSites) + " sites. Remove one first."}
)

func (h *Handler) answerError(w http.ResponseWriter, what string, err error) {
	var ue userError
	if errors.As(err, &ue) {
		jsonError(w, ue.status, ue.msg)
		return
	}
	h.fail(w, what, err)
}

var (
	uuidRe  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	noteRe  = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
	slugRe  = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	imageRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func (h *Handler) caller(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
	id, ok := h.cfg.Auth(w, r, mutation)
	if !ok {
		return id, false
	}
	rl := h.readRL
	if mutation {
		rl = h.writeRL
	}
	if !rl.Allow(id.UserID) {
		tooMany(w)
		return id, false
	}
	return id, true
}

// siteCaller is caller for a change to the site in the path. A malformed id
// answers like one that doesn't exist.
func (h *Handler) siteCaller(w http.ResponseWriter, r *http.Request) (identity.Identity, string, bool) {
	id, ok := h.caller(w, r, true)
	if !ok {
		return id, "", false
	}
	site := r.PathValue("id")
	if !uuidRe.MatchString(site) {
		h.answerError(w, "site", errNoSite)
		return id, "", false
	}
	return id, site, true
}

func (h *Handler) canPublish(ctx context.Context, id identity.Identity) (bool, error) {
	if h.cfg.CanPublish == nil {
		return true, nil
	}
	return h.cfg.CanPublish(ctx, id)
}

// entitled answers the request itself when the plan doesn't include
// publishing.
func (h *Handler) entitled(w http.ResponseWriter, r *http.Request, id identity.Identity) bool {
	can, err := h.canPublish(r.Context(), id)
	if err == nil && !can {
		err = errPlan
	}
	if err != nil {
		h.answerError(w, "publish entitlement", err)
		return false
	}
	return true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

// lockUser serializes one user's changes, so limits and slugs hold.
func lockUser(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sites:' || $1, 0))`, userID)
	return err
}
