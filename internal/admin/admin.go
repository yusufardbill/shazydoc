// Package admin is the server admin's API (/api/admin/*): who has accounts
// and syncs, their plans, and a few support actions. Admins are the
// signed-in accounts whose email is in ADMIN_EMAILS; with no admins set
// every route answers 404, as it does for anyone else.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/identity"
)

// Config wires the handler.
type Config struct {
	Auth   identity.Authenticator
	Admins map[string]bool // lowercased emails (billing.ParseEmails)
	Plans  *billing.Plans
	Log    *slog.Logger
}

// Handler serves /api/admin/*.
type Handler struct {
	cfg Config
	db  *pgxpool.Pool
	mux *http.ServeMux
}

// New builds the handler.
func New(pool *pgxpool.Pool, cfg Config) *Handler {
	h := &Handler{cfg: cfg, db: pool, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /api/admin/summary", h.admin(false, h.handleSummary))
	h.mux.HandleFunc("GET /api/admin/users", h.admin(false, h.handleUsers))
	h.mux.HandleFunc("GET /api/admin/subscriptions", h.admin(false, h.handleSubscriptions))
	h.mux.HandleFunc("POST /api/admin/plans/grant", h.admin(true, h.handleGrant))
	h.mux.HandleFunc("POST /api/admin/plans/end", h.admin(true, h.handleEnd))
	h.mux.HandleFunc("POST /api/admin/users/{id}/revoke-mcp-tokens", h.admin(true, h.handleRevokeTokens))
	h.mux.HandleFunc("POST /api/admin/users/{id}/sign-out", h.admin(true, h.handleSignOut))
	h.mux.HandleFunc("/api/admin/", func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") })
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

// admin lets only admins through; everyone else, signed in or not, gets
// the same 404 as an unknown route.
func (h *Handler) admin(mutation bool, next func(http.ResponseWriter, *http.Request, identity.Identity)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if len(h.cfg.Admins) == 0 {
			jsonError(w, http.StatusNotFound, "not found")
			return
		}
		id, ok := h.cfg.Auth(w, r, mutation)
		if !ok {
			return
		}
		if !h.cfg.Admins[strings.ToLower(id.Email)] {
			jsonError(w, http.StatusNotFound, "not found")
			return
		}
		next(w, r, id)
	}
}

// Summary is the dashboard's top line.
type Summary struct {
	Users         int `json:"users"`
	SyncingUsers  int `json:"syncing_users"`  // have at least one note on the server
	ActiveDevices int `json:"active_devices"` // signed-in browsers
	ActivePlans   int `json:"active_plans"`   // subscriptions running now
	Workspaces    int `json:"workspaces"`
}

func (h *Handler) handleSummary(w http.ResponseWriter, r *http.Request, _ identity.Identity) {
	var s Summary
	err := h.db.QueryRow(r.Context(), `SELECT
		(SELECT count(*) FROM users),
		(SELECT count(DISTINCT user_id) FROM notes WHERE deleted_at IS NULL),
		(SELECT count(*) FROM devices WHERE revoked_at IS NULL),
		(SELECT count(*) FROM subscriptions WHERE canceled_at IS NULL AND starts_at <= now() AND ends_at > now()),
		(SELECT count(*) FROM workspaces)`).Scan(&s.Users, &s.SyncingUsers, &s.ActiveDevices, &s.ActivePlans, &s.Workspaces)
	if err != nil {
		h.fail(w, "admin summary", err)
		return
	}
	writeJSON(w, http.StatusOK, s)
}

// User is one account as the admin sees it. It never includes note content.
type User struct {
	ID            string             `json:"id"`
	Email         string             `json:"email"`
	Name          string             `json:"name"`
	CreatedAt     time.Time          `json:"created_at"`
	Plan          *billing.Effective `json:"plan"`
	SyncedNotes   int                `json:"synced_notes"`
	SyncedBytes   int64              `json:"synced_bytes"`
	LastSyncAt    *time.Time         `json:"last_sync_at"` // newest note change on the server
	ActiveDevices int                `json:"active_devices"`
	LastSeenAt    *time.Time         `json:"last_seen_at"`
	MCPTokens     int                `json:"mcp_tokens"` // active ones
}

const pageSize = 50

// handleUsers lists accounts, most recently seen first. ?q= filters by
// email, ?syncing=true keeps accounts with notes on the server, ?offset=
// pages by 50.
func (h *Handler) handleUsers(w http.ResponseWriter, r *http.Request, _ identity.Identity) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	offset = max(offset, 0)
	syncing := r.URL.Query().Get("syncing") == "true"
	rows, err := h.db.Query(r.Context(), `SELECT u.id::text, u.email, u.name, u.created_at,
			COALESCE(n.notes, 0), COALESCE(n.bytes, 0), n.last_sync,
			COALESCE(d.devices, 0), d.last_seen, COALESCE(t.tokens, 0)
		FROM users u
		LEFT JOIN (SELECT user_id, count(*) AS notes, sum(length(content_md))::bigint AS bytes, max(updated_at) AS last_sync
			FROM notes WHERE deleted_at IS NULL GROUP BY user_id) n ON n.user_id = u.id
		LEFT JOIN (SELECT user_id, count(*) FILTER (WHERE revoked_at IS NULL) AS devices, max(last_seen_at) AS last_seen
			FROM devices GROUP BY user_id) d ON d.user_id = u.id
		LEFT JOIN (SELECT user_id, count(*) AS tokens FROM mcp_tokens
			WHERE revoked_at IS NULL AND expires_at > now() GROUP BY user_id) t ON t.user_id = u.id
		WHERE ($1 = '' OR strpos(u.email, $1) > 0) AND (NOT $2 OR n.notes > 0)
		ORDER BY d.last_seen DESC NULLS LAST, u.created_at DESC
		LIMIT $3 OFFSET $4`, q, syncing, pageSize+1, offset)
	if err != nil {
		h.fail(w, "admin users", err)
		return
	}
	users, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (User, error) {
		var u User
		err := row.Scan(&u.ID, &u.Email, &u.Name, &u.CreatedAt, &u.SyncedNotes, &u.SyncedBytes, &u.LastSyncAt,
			&u.ActiveDevices, &u.LastSeenAt, &u.MCPTokens)
		return u, err
	})
	if err != nil {
		h.fail(w, "admin users", err)
		return
	}
	more := len(users) > pageSize
	if more {
		users = users[:pageSize]
	}
	for i := range users {
		e, err := h.cfg.Plans.Effective(r.Context(), identity.Identity{UserID: users[i].ID, Email: users[i].Email})
		if err != nil {
			h.fail(w, "admin users plan", err)
			return
		}
		users[i].Plan = &e
	}
	resp := map[string]any{"users": users}
	if more {
		resp["next_offset"] = offset + pageSize
	}
	writeJSON(w, http.StatusOK, resp)
}

// SubscriptionView is billing.Subscription with its status now.
type SubscriptionView struct {
	ID         string     `json:"id"`
	Email      string     `json:"email"`
	Plan       string     `json:"plan"`
	Period     string     `json:"period"`
	StartsAt   time.Time  `json:"starts_at"`
	EndsAt     time.Time  `json:"ends_at"`
	Note       string     `json:"note"`
	CreatedAt  time.Time  `json:"created_at"`
	CanceledAt *time.Time `json:"canceled_at"`
	Status     string     `json:"status"`
}

func view(s billing.Subscription, now time.Time) SubscriptionView {
	return SubscriptionView{ID: s.ID, Email: s.Email, Plan: s.Plan, Period: s.Period, StartsAt: s.StartsAt, EndsAt: s.EndsAt,
		Note: s.Note, CreatedAt: s.CreatedAt, CanceledAt: s.CanceledAt, Status: s.Status(now)}
}

// handleSubscriptions lists subscription records, newest first (?email=
// for one account), the same list as `shazydoc plan list`.
func (h *Handler) handleSubscriptions(w http.ResponseWriter, r *http.Request, _ identity.Identity) {
	subs, err := h.cfg.Plans.List(r.Context(), r.URL.Query().Get("email"))
	if err != nil {
		h.fail(w, "admin subscriptions", err)
		return
	}
	now := time.Now()
	out := make([]SubscriptionView, 0, len(subs))
	for _, s := range subs {
		out = append(out, view(s, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": out})
}

type grantRequest struct {
	Email  string `json:"email"`
	Plan   string `json:"plan"`
	Period string `json:"period"` // monthly (default) | yearly | custom
	From   string `json:"from"`   // optional YYYY-MM-DD
	Until  string `json:"until"`  // YYYY-MM-DD, needed for custom
	Note   string `json:"note"`
}

func parseDay(v string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return nil, errors.New("dates must look like 2026-01-31")
	}
	return &t, nil
}

// handleGrant records one period of a plan, as `shazydoc plan grant` does.
func (h *Handler) handleGrant(w http.ResponseWriter, r *http.Request, id identity.Identity) {
	var req grantRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Period == "" {
		req.Period = "monthly"
	}
	from, err := parseDay(req.From)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	until, err := parseDay(req.Until)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	s, err := h.cfg.Plans.GrantPlan(r.Context(), billing.Grant{Email: req.Email, Plan: req.Plan, Period: req.Period,
		From: from, Until: until, Note: req.Note, ActorID: id.UserID})
	if err != nil {
		h.planError(w, "admin grant", err)
		return
	}
	writeJSON(w, http.StatusCreated, view(s, time.Now()))
}

// handleEnd stops an account's current and upcoming plans now.
func (h *Handler) handleEnd(w http.ResponseWriter, r *http.Request, id identity.Identity) {
	var req struct {
		Email string `json:"email"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	n, err := h.cfg.Plans.EndPlans(r.Context(), req.Email, id.UserID)
	if err != nil {
		h.planError(w, "admin end plan", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"ended": n})
}

// handleRevokeTokens revokes every MCP token of an account (the user can
// make new ones in Account → AI access).
func (h *Handler) handleRevokeTokens(w http.ResponseWriter, r *http.Request, id identity.Identity) {
	h.act(w, r, id, audit.AdminRevokeMCPTokens, func(ctx context.Context, tx pgx.Tx, userID string) (int64, error) {
		tag, err := tx.Exec(ctx, `UPDATE mcp_tokens SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID)
		return tag.RowsAffected(), err
	})
}

// handleSignOut ends every session of an account and frees its devices;
// the user signs in again with a new link.
func (h *Handler) handleSignOut(w http.ResponseWriter, r *http.Request, id identity.Identity) {
	h.act(w, r, id, audit.AdminSignOut, func(ctx context.Context, tx pgx.Tx, userID string) (int64, error) {
		if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID); err != nil {
			return 0, err
		}
		tag, err := tx.Exec(ctx, `UPDATE devices SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL`, userID)
		return tag.RowsAffected(), err
	})
}

// act runs a support action on the account in the path and logs it.
func (h *Handler) act(w http.ResponseWriter, r *http.Request, id identity.Identity, action string,
	run func(context.Context, pgx.Tx, string) (int64, error)) {
	userID := r.PathValue("id")
	var n int64
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		var email string
		if err := tx.QueryRow(r.Context(), `SELECT email FROM users WHERE id::text = $1`, userID).Scan(&email); err != nil {
			return err
		}
		var err error
		if n, err = run(r.Context(), tx, userID); err != nil {
			return err
		}
		return audit.Log(r.Context(), tx, audit.Entry{ActorID: id.UserID, Action: action, TargetUserID: userID,
			TargetEmail: email, Detail: map[string]any{"count": n}})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		jsonError(w, http.StatusNotFound, "no account with that id")
		return
	}
	if err != nil {
		h.fail(w, action, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"revoked": n})
}

// planError shows billing's own messages (bad plan, no account) as 400.
func (h *Handler) planError(w http.ResponseWriter, what string, err error) {
	var pe billing.InputError
	if errors.Is(err, billing.ErrNoAccount) || errors.As(err, &pe) {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.fail(w, what, err)
}

func (h *Handler) fail(w http.ResponseWriter, what string, err error) {
	h.cfg.Log.Error(what, "err", err)
	jsonError(w, http.StatusInternalServerError, "something went wrong")
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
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
