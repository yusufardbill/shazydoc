// Package notesync is cloud sync for notes (M3): a pull endpoint that returns
// changes after a cursor, and a push endpoint that applies the client's
// changes with the last-write-wins rule from docs/architecture/stack.md §3D. A version that
// loses a conflict is saved to note_history, never silently dropped.
package notesync

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

// Limits. MaxNoteBytes matches the editor's 1M-character cap at its worst
// case in UTF-8, so any note the app accepts can sync. MaxTotalBytes and
// MaxNotes are the ceiling; each account's plan quota may be smaller.
const (
	MaxNoteBytes  = 3_000_000
	MaxTotalBytes = 200 << 20 // content of live notes per scope
	MaxNotes      = 20_000    // live notes per scope
	MaxPushNotes  = 100
	maxPushBody   = 8 << 20
	pullPageNotes = 500
	pullPageBytes = 4 << 20
	historyKeep   = 20 // newest conflict versions kept per note
	maxTitleBytes = 1000
	maxSnipBytes  = 2000
)

// Identity is the signed-in caller.
type Identity = identity.Identity

// Authenticator checks the caller's session (see identity.Authenticator).
type Authenticator = identity.Authenticator

// Entitlement returns the caller's sync quota (billing.Plans.QuotaFor). A
// zero quota means the plan has no cloud sync.
type Entitlement func(ctx context.Context, id Identity) (billing.Quota, error)

// Allow turns a yes/no rule into an Entitlement: yes gets the paid quota.
func Allow(ok func(ctx context.Context, id Identity) (bool, error)) Entitlement {
	return func(ctx context.Context, id Identity) (billing.Quota, error) {
		yes, err := ok(ctx, id)
		if err != nil || !yes {
			return billing.Quota{}, err
		}
		return billing.PaidQuota, nil
	}
}

// AllowEmails grants sync to the listed emails only, or to every signed-in
// user when the list is empty.
func AllowEmails(emails []string) Entitlement {
	allowed := map[string]bool{}
	for _, e := range emails {
		if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
			allowed[e] = true
		}
	}
	return Allow(func(_ context.Context, id Identity) (bool, error) {
		return len(allowed) == 0 || allowed[strings.ToLower(id.Email)], nil
	})
}

// Handler serves /api/sync/...
type Handler struct {
	store   *Store
	auth    Authenticator
	entitle Entitlement
	log     *slog.Logger
	mux     *http.ServeMux
	pullRL  *ratelimit.Limiter
	pushRL  *ratelimit.Limiter
	imageRL *ratelimit.Limiter
	now     func() time.Time
}

// New builds the handler. entitle may be nil (every signed-in user).
func New(pool *pgxpool.Pool, auth Authenticator, entitle Entitlement, log *slog.Logger) *Handler {
	if entitle == nil {
		entitle = AllowEmails(nil)
	}
	h := &Handler{
		store:   &Store{db: pool, maxBytes: MaxTotalBytes, maxNotes: MaxNotes, pageSize: pullPageNotes},
		auth:    auth,
		entitle: entitle,
		log:     log,
		mux:     http.NewServeMux(),
		pullRL:  ratelimit.New(120, time.Minute),
		pushRL:  ratelimit.New(60, time.Minute),
		imageRL: ratelimit.New(300, time.Minute),
		now:     time.Now,
	}
	h.mux.HandleFunc("GET /api/sync/status", h.handleStatus)
	h.mux.HandleFunc("GET /api/sync/pull", h.handlePull)
	h.mux.HandleFunc("POST /api/sync/push", h.handlePush)
	h.mux.HandleFunc("GET /api/sync/history", h.handleHistory)
	h.mux.HandleFunc("POST /api/sync/images/check", h.handleImageCheck)
	h.mux.HandleFunc("PUT /api/sync/images/{id}", h.handleImagePut)
	h.mux.HandleFunc("GET /api/sync/images/{id}", h.handleImageGet)
	h.mux.HandleFunc("/api/sync/", func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") })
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
	h.log.Error(what, "err", err)
	jsonError(w, http.StatusInternalServerError, "something went wrong")
}

// caller authenticates, rate limits and picks the scope: the caller's own
// notes, or with ?workspace=<id> that workspace's notes. Pushing personal
// notes goes by the caller's plan quota; reading them doesn't, so an
// account over its quota can still download and export its notes
// (graceful downgrade). A workspace's notes need membership, which the
// store checks in each transaction.
func (h *Handler) caller(w http.ResponseWriter, r *http.Request, mutation bool, rl *ratelimit.Limiter) (Scope, bool) {
	id, ok := h.auth(w, r, mutation)
	if !ok {
		return Scope{}, false
	}
	if !rl.Allow(id.UserID) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Syncing too often. Try again in a minute.")
		return Scope{}, false
	}
	if ws := r.URL.Query().Get("workspace"); ws != "" {
		if !uuidRe.MatchString(ws) {
			jsonError(w, http.StatusNotFound, ErrNoAccess.Error())
			return Scope{}, false
		}
		return Workspace(ws, id.UserID), true
	}
	if !mutation {
		return Personal(id.UserID), true
	}
	q, err := h.entitle(r.Context(), id)
	if err != nil {
		h.fail(w, "sync entitlement", err)
		return Scope{}, false
	}
	if q.Notes == 0 {
		jsonError(w, http.StatusForbidden, "Cloud sync isn't included in your plan. Your synced notes stay readable here.")
		return Scope{}, false
	}
	return Personal(id.UserID).WithQuota(q), true
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// storeError answers a failed store call.
func (h *Handler) storeError(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, ErrNoAccess):
		jsonError(w, http.StatusNotFound, "This workspace doesn't exist or you're no longer a member.")
	case errors.Is(err, ErrReadOnly):
		jsonError(w, http.StatusForbidden, "You have view-only access to this workspace.")
	case errors.Is(err, ErrPlanEnded):
		jsonError(w, http.StatusForbidden, "This workspace's plan has ended, so its notes are read-only. Reading and export still work.")
	default:
		h.fail(w, what, err)
	}
}

type limits struct {
	NoteBytes  int   `json:"note_bytes"`
	TotalBytes int64 `json:"total_bytes"`
	Notes      int   `json:"notes"`
	PushNotes  int   `json:"push_notes"`
	ImageBytes int64 `json:"image_bytes"`
}

// limitsOf is what an account with quota q may sync.
func limitsOf(q billing.Quota) limits {
	l := limits{NoteBytes: MaxNoteBytes, TotalBytes: min(q.Bytes, MaxTotalBytes), Notes: min(q.Notes, MaxNotes), PushNotes: MaxPushNotes,
		ImageBytes: imageLimit(q.ImageBytes)}
	l.NoteBytes = int(min(int64(l.NoteBytes), l.TotalBytes))
	return l
}

// handleStatus tells the app whether sync is on for this account, with the
// account's usage and limits.
func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := h.auth(w, r, false)
	if !ok {
		return
	}
	if !h.pullRL.Allow(id.UserID) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Syncing too often. Try again in a minute.")
		return
	}
	q, err := h.entitle(r.Context(), id)
	if err != nil {
		h.fail(w, "sync entitlement", err)
		return
	}
	u, err := h.store.Usage(r.Context(), Personal(id.UserID))
	if err != nil {
		h.fail(w, "sync usage", err)
		return
	}
	if q.Notes == 0 {
		// read_only: the plan ended but the account has synced notes, which
		// it can still pull (graceful downgrade).
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "read_only": u.Notes > 0, "usage": u})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "usage": u, "limits": limitsOf(q)})
}

type pullResponse struct {
	Notes  []Note `json:"notes"`
	Cursor int64  `json:"cursor"`
	More   bool   `json:"more"`
}

func (h *Handler) handlePull(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.caller(w, r, false, h.pullRL)
	if !ok {
		return
	}
	var cursor int64
	if c := r.URL.Query().Get("cursor"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil || n < 0 {
			jsonError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		cursor = n
	}
	notes, next, more, err := h.store.Pull(r.Context(), sc, cursor)
	if err != nil {
		h.storeError(w, "sync pull", err)
		return
	}
	if notes == nil {
		notes = []Note{}
	}
	writeJSON(w, http.StatusOK, pullResponse{Notes: notes, Cursor: next, More: more})
}

type pushRequest struct {
	Notes []Change `json:"notes"`
}

type pushResponse struct {
	Results []Result `json:"results"`
}

func (h *Handler) handlePush(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.caller(w, r, true, h.pushRL)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPushBody)
	var in pushRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if len(in.Notes) == 0 || len(in.Notes) > MaxPushNotes {
		jsonError(w, http.StatusBadRequest, "send between 1 and "+strconv.Itoa(MaxPushNotes)+" notes")
		return
	}
	seen := map[string]bool{}
	for _, c := range in.Notes {
		if seen[c.ID] {
			jsonError(w, http.StatusBadRequest, "duplicate note id")
			return
		}
		seen[c.ID] = true
	}
	results, err := h.store.Push(r.Context(), sc, in.Notes, h.now())
	if err != nil {
		h.storeError(w, "sync push", err)
		return
	}
	writeJSON(w, http.StatusOK, pushResponse{Results: results})
}

// handleHistory returns the versions of a note that lost a conflict on the
// server, so the app can show them next to its own history.
func (h *Handler) handleHistory(w http.ResponseWriter, r *http.Request) {
	sc, ok := h.caller(w, r, false, h.pullRL)
	if !ok {
		return
	}
	noteID := r.URL.Query().Get("note")
	if !idRe.MatchString(noteID) {
		jsonError(w, http.StatusBadRequest, "invalid note id")
		return
	}
	items, err := h.store.History(r.Context(), sc, noteID)
	if err != nil {
		h.storeError(w, "sync history", err)
		return
	}
	if items == nil {
		items = []HistoryEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": items})
}
