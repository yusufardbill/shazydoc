package aidocs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/core"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

var (
	uuidRe   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	noteIDRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)
)

// Config wires the handler to the server.
type Config struct {
	Auth     identity.Authenticator
	ClientIP func(r *http.Request) string
	Log      *slog.Logger
}

// Handler serves the review queue (/api/review/), feed approvals
// (/api/ai/tokens/), the CLI's token API (/api/ai/docs, /api/ai/proposals)
// and the Read-Only Feed (/feed).
type Handler struct {
	store  *Store
	cfg    Config
	mux    *http.ServeMux
	ipRL   *ratelimit.Limiter
	userRL *ratelimit.Limiter
	tokRL  *ratelimit.Limiter
}

// New returns the handler and its store (the MCP server shares the store).
func New(pool *pgxpool.Pool, cfg Config) (*Handler, *Store) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.ClientIP == nil {
		cfg.ClientIP = func(r *http.Request) string { return r.RemoteAddr }
	}
	st := NewStore(pool)
	h := &Handler{store: st, cfg: cfg, mux: http.NewServeMux(),
		ipRL: ratelimit.New(240, time.Minute), userRL: ratelimit.New(60, time.Minute), tokRL: ratelimit.New(60, time.Minute)}
	h.mux.HandleFunc("GET /api/review/{ws}", h.handleQueue)
	h.mux.HandleFunc("POST /api/review/{ws}/{id}/{action}", h.handleDecide)
	h.mux.HandleFunc("GET /api/ai/tokens/{id}/findings", h.handleFindings)
	h.mux.HandleFunc("POST /api/ai/tokens/{id}/approve", h.handleApprove)
	h.mux.HandleFunc("GET /api/ai/docs", h.handleDocs)
	h.mux.HandleFunc("POST /api/ai/proposals", h.handlePropose)
	h.mux.HandleFunc("GET /feed", h.handleFeed)
	h.mux.HandleFunc("GET /feed/{token}", h.handleFeed)
	h.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") })
	return h, st
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Robots-Tag", "noindex")
	h.mux.ServeHTTP(w, r)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// answer maps store errors to responses; anything unexpected is logged.
func (h *Handler) answer(w http.ResponseWriter, what string, err error) {
	var stale StaleError
	switch {
	case errors.As(err, &stale), errors.Is(err, ErrOutdated):
		jsonError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNotFound):
		jsonError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrHumanOnly), errors.Is(err, ErrPlanEnded):
		jsonError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrRateLimited), errors.Is(err, ErrQueueFull):
		w.Header().Set("Retry-After", "3600")
		jsonError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, ErrDecided):
		jsonError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNoChange), errors.Is(err, ErrTooLarge), errors.Is(err, ErrBadText), errors.Is(err, ErrNoMessage),
		errors.Is(err, ErrFindings):
		jsonError(w, http.StatusBadRequest, err.Error())
	default:
		var me core.MergeError
		if errors.As(err, &me) {
			jsonError(w, http.StatusBadRequest, me.Error())
			return
		}
		// Messages from the sync rules (verify lock, quotas) are for people.
		if err != nil && strings.HasPrefix(err.Error(), "Only the workspace owner") {
			jsonError(w, http.StatusForbidden, err.Error())
			return
		}
		h.cfg.Log.Error(what, "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

func (h *Handler) session(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
	id, ok := h.cfg.Auth(w, r, mutation)
	if !ok {
		return id, false
	}
	if !h.userRL.Allow(id.UserID) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
		return id, false
	}
	return id, true
}

// ---------- review queue (owners and editors, session) ----------

func (h *Handler) handleQueue(w http.ResponseWriter, r *http.Request) {
	id, ok := h.session(w, r, false)
	if !ok {
		return
	}
	ws := r.PathValue("ws")
	if !uuidRe.MatchString(ws) {
		jsonError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	items, err := h.store.Queue(r.Context(), ws, id.UserID, r.URL.Query().Get("status"))
	if err != nil {
		h.answer(w, "review queue", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"proposals": items})
}

func (h *Handler) handleDecide(w http.ResponseWriter, r *http.Request) {
	id, ok := h.session(w, r, true)
	if !ok {
		return
	}
	ws, pid, action := r.PathValue("ws"), r.PathValue("id"), r.PathValue("action")
	if !uuidRe.MatchString(ws) || !uuidRe.MatchString(pid) {
		jsonError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	var in struct {
		AcknowledgeFindings bool `json:"acknowledge_findings"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in, 1<<10) {
		return
	}
	if err := h.store.Decide(r.Context(), ws, id.UserID, pid, action, in.AcknowledgeFindings); err != nil {
		h.answer(w, "decide proposal", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------- token callers ----------

func bearer(r *http.Request) string {
	v := r.Header.Get("Authorization")
	if len(v) > 7 && strings.EqualFold(v[:7], "bearer ") {
		return strings.TrimSpace(v[7:])
	}
	return ""
}

// token authenticates a scoped token for one of scopes.
func (h *Handler) token(w http.ResponseWriter, r *http.Request, tok string, scopes ...string) (Caller, bool) {
	if !h.ipRL.Allow(h.cfg.ClientIP(r)) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
		return Caller{}, false
	}
	for _, scope := range scopes {
		c, ok, err := h.store.Lookup(r.Context(), tok, scope)
		if err != nil {
			h.answer(w, "ai token lookup", err)
			return c, false
		}
		if ok {
			if !h.tokRL.Allow(c.TokenID) {
				w.Header().Set("Retry-After", "60")
				jsonError(w, http.StatusTooManyRequests, "This token is limited to 60 requests a minute.")
				return c, false
			}
			return c, true
		}
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="shazydoc"`)
	jsonError(w, http.StatusUnauthorized, "Missing, expired or revoked token. Workspace AI tokens are made in Shazydoc under Account, AI access.")
	return Caller{}, false
}

type docJSON struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Version      int       `json:"version"`
	Status       string    `json:"status"`
	AISafe       bool      `json:"ai_safe"`
	Roles        []string  `json:"roles"`
	LastVerified string    `json:"last_verified"`
	Stale        string    `json:"stale"`
	UpdatedAt    time.Time `json:"updated_at"`
	Content      string    `json:"content_md"`
}

// handleDocs is the CLI's pull: every document the token may read.
// Developer tokens get lens views (placeholders for other roles' blocks)
// that can be proposed back as they are.
func (h *Handler) handleDocs(w http.ResponseWriter, r *http.Request) {
	c, ok := h.token(w, r, bearer(r), ScopeDeveloper, ScopeFeedback)
	if !ok {
		return
	}
	docs, err := h.store.Docs(r.Context(), c)
	if err != nil {
		h.answer(w, "ai docs", err)
		return
	}
	out := make([]docJSON, 0, len(docs))
	for _, d := range docs {
		if c.Scope == ScopeDeveloper {
			full, err := h.store.Doc(r.Context(), c, d.ID, true)
			if err != nil {
				continue // changed meanwhile
			}
			d = full
		}
		out = append(out, docJSON{ID: d.ID, Title: d.Title, Version: d.Version, Status: d.Meta.Status, AISafe: d.Meta.AISafe,
			Roles: d.Meta.Roles, LastVerified: d.Meta.LastVerified, Stale: d.Stale, UpdatedAt: d.UpdatedAt, Content: d.Content})
	}
	writeJSON(w, http.StatusOK, map[string]any{"scope": c.Scope, "lens": c.Lens, "docs": out})
}

// handlePropose is the CLI's propose (and flag).
func (h *Handler) handlePropose(w http.ResponseWriter, r *http.Request) {
	c, ok := h.token(w, r, bearer(r), ScopeDeveloper, ScopeFeedback)
	if !ok {
		return
	}
	var in struct {
		Kind        string `json:"kind"`
		NoteID      string `json:"note_id"`
		BaseVersion *int   `json:"base_version"`
		ContentMD   string `json:"content_md"`
		Message     string `json:"message"`
	}
	if !decode(w, r, &in, 4<<20) {
		return
	}
	if !noteIDRe.MatchString(in.NoteID) {
		jsonError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	switch in.Kind {
	case "mismatch":
		id, err := h.store.Flag(r.Context(), c, in.NoteID, in.Message)
		if err != nil {
			h.answer(w, "flag mismatch", err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	case "", "update":
		if in.BaseVersion == nil {
			jsonError(w, http.StatusBadRequest, "base_version is required.")
			return
		}
		id, findings, err := h.store.Propose(r.Context(), c, in.NoteID, *in.BaseVersion, in.ContentMD, in.Message)
		if err != nil {
			h.answer(w, "propose update", err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "findings": findings})
	default:
		jsonError(w, http.StatusBadRequest, "kind is update or mismatch.")
	}
}

// ---------- Read-Only Feed ----------

// FeedPack compiles the feed for a feedback token: verified, AI-safe
// documents for its lens, with the header and freshness lines.
func (s *Store) FeedPack(ctx context.Context, c Caller) (string, []core.Finding, error) {
	docs, err := s.Docs(ctx, c)
	if err != nil {
		return "", nil, err
	}
	var title string
	_ = s.db.QueryRow(ctx, `SELECT name FROM workspaces WHERE id = $1`, c.WorkspaceID).Scan(&title)
	pd := make([]PackDoc, 0, len(docs))
	for _, d := range docs {
		pd = append(pd, PackDoc{ID: d.ID, Title: d.Title, Content: d.Content, Meta: d.Meta, Stale: d.Stale})
	}
	text, _ := CompileText(pd, PackOptions{Title: title, Lens: c.Lens, Header: true, Freshness: true, Nonce: nonce(), Now: s.now()})
	return text, core.Scan(text), nil
}

func unapproved(found []core.Finding, approved []string) []core.Finding {
	ok := map[string]bool{}
	for _, a := range approved {
		ok[a] = true
	}
	var out []core.Finding
	for _, f := range found {
		if !ok[f.Fingerprint] {
			out = append(out, f)
		}
	}
	return out
}

func (h *Handler) handleFeed(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("token")
	if tok == "" {
		tok = bearer(r)
	}
	c, ok := h.token(w, r, tok, ScopeFeedback)
	if !ok {
		return
	}
	text, found, err := h.store.FeedPack(r.Context(), c)
	if err != nil {
		h.answer(w, "feed", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	if held := unapproved(found, c.approved); len(held) > 0 {
		// Held until the token's owner reviews the findings (docs/planning/phase-2.md P2.3).
		w.WriteHeader(http.StatusLocked)
		_, _ = w.Write([]byte("This feed is on hold: the secret scanner found something that may be private. " +
			"The token's owner can review it in Shazydoc under Account, AI access.\n"))
		return
	}
	h.cfg.Log.Info("feed read", "token_id", c.TokenID, "workspace_id", c.WorkspaceID, "bytes", len(text))
	_, _ = w.Write([]byte(text))
}

// ownFeedToken loads the session user's live feedback token.
func (h *Handler) ownFeedToken(ctx context.Context, userID, id string) (Caller, error) {
	var c Caller
	err := h.store.db.QueryRow(ctx, `SELECT t.id::text, t.user_id::text, t.workspace_id::text, t.lens, t.scope, t.approved_findings
		FROM mcp_tokens t WHERE t.id = $1 AND t.user_id = $2 AND t.scope = 'feedback' AND t.revoked_at IS NULL AND t.expires_at > now()`,
		id, userID).Scan(&c.TokenID, &c.UserID, &c.WorkspaceID, &c.Lens, &c.Scope, &c.approved)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

type findingJSON struct {
	Rule        string `json:"rule"`
	Label       string `json:"label"`
	Line        int    `json:"line"`
	Excerpt     string `json:"excerpt"`
	Fingerprint string `json:"fingerprint"`
	Approved    bool   `json:"approved"`
}

func (h *Handler) handleFindings(w http.ResponseWriter, r *http.Request) {
	id, ok := h.session(w, r, false)
	if !ok {
		return
	}
	tid := r.PathValue("id")
	if !uuidRe.MatchString(tid) {
		jsonError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	c, err := h.ownFeedToken(r.Context(), id.UserID, tid)
	if err != nil {
		h.answer(w, "feed findings", err)
		return
	}
	_, found, err := h.store.FeedPack(r.Context(), c)
	if err != nil {
		h.answer(w, "feed findings", err)
		return
	}
	held := map[string]bool{}
	for _, f := range unapproved(found, c.approved) {
		held[f.Fingerprint] = true
	}
	out := []findingJSON{}
	for _, f := range found {
		out = append(out, findingJSON{f.Rule, f.Label, f.Line, f.Excerpt, f.Fingerprint, !held[f.Fingerprint]})
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": out, "held": len(held) > 0})
}

func (h *Handler) handleApprove(w http.ResponseWriter, r *http.Request) {
	id, ok := h.session(w, r, true)
	if !ok {
		return
	}
	tid := r.PathValue("id")
	if !uuidRe.MatchString(tid) {
		jsonError(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	var in struct {
		Fingerprints []string `json:"fingerprints"`
	}
	if !decode(w, r, &in, 16<<10) {
		return
	}
	c, err := h.ownFeedToken(r.Context(), id.UserID, tid)
	if err != nil {
		h.answer(w, "approve findings", err)
		return
	}
	_, found, err := h.store.FeedPack(r.Context(), c)
	if err != nil {
		h.answer(w, "approve findings", err)
		return
	}
	// Only fingerprints the feed shows now can be approved.
	current := map[string]bool{}
	for _, f := range found {
		current[f.Fingerprint] = true
	}
	keep := append([]string{}, c.approved...)
	for _, fp := range in.Fingerprints {
		if current[fp] && len(keep) < 500 {
			keep = append(keep, fp)
		}
	}
	err = pgx.BeginFunc(r.Context(), h.store.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `UPDATE mcp_tokens SET approved_findings = $3 WHERE id = $1 AND user_id = $2`, tid, id.UserID, keep); err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Entry{WorkspaceID: c.WorkspaceID, ActorID: id.UserID, Action: audit.FeedApprove,
			Detail: map[string]any{"token_id": tid, "count": len(keep) - len(c.approved)}})
	})
	if err != nil {
		h.answer(w, "approve findings", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
