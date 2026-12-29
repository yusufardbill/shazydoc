// Package account is the account's own data rights: export everything the
// server keeps for an account as JSON, and delete the account.
package account

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/identity"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

// Config wires the handler.
type Config struct {
	Auth identity.Authenticator
	// ClearSession removes the session cookie once the account is gone.
	ClearSession func(w http.ResponseWriter)
	Log          *slog.Logger
}

// Handler serves GET /api/account/export and DELETE /api/account.
type Handler struct {
	cfg      Config
	db       *pgxpool.Pool
	mux      *http.ServeMux
	exportRL *ratelimit.Limiter
	deleteRL *ratelimit.Limiter
}

// New builds the handler.
func New(pool *pgxpool.Pool, cfg Config) *Handler {
	h := &Handler{cfg: cfg, db: pool, mux: http.NewServeMux(),
		exportRL: ratelimit.New(5, time.Hour), deleteRL: ratelimit.New(5, time.Hour)}
	h.mux.HandleFunc("GET /api/account/export", h.handleExport)
	h.mux.HandleFunc("DELETE /api/account", h.handleDelete)
	h.mux.HandleFunc("/api/account/", func(w http.ResponseWriter, r *http.Request) { jsonError(w, http.StatusNotFound, "not found") })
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

func tooMany(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "3600")
	jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in an hour.")
}

// ErrSharedWorkspaces: the account owns workspaces other people use.
var ErrSharedWorkspaces = errors.New("owns shared workspaces")

// Delete removes the account and everything that belongs only to it:
// personal notes and history, devices and sessions, subscriptions, share
// links, sites and articles, MCP tokens, and workspaces it owns alone. It refuses while the
// account owns a workspace that has other members, so nobody loses a team's
// notes by surprise. Old sign-in links and pending invites for the email go too.
// The audit log keeps an "account.delete" row with the old id, no email.
func Delete(ctx context.Context, pool *pgxpool.Pool, userID string) (workspaces int, err error) {
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var email string
		if err := tx.QueryRow(ctx, `SELECT email FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&email); err != nil {
			return err
		}
		var shared bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspaces w JOIN workspace_members m ON m.workspace_id = w.id
			WHERE w.owner_id = $1 AND m.user_id <> $1)`, userID).Scan(&shared); err != nil {
			return err
		}
		if shared {
			return ErrSharedWorkspaces
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspaces WHERE owner_id = $1`, userID).Scan(&workspaces); err != nil {
			return err
		}
		for _, q := range []string{
			`DELETE FROM magic_links WHERE email = $1`,
			`DELETE FROM workspace_invites WHERE email = $1`,
		} {
			if _, err := tx.Exec(ctx, q, email); err != nil {
				return err
			}
		}
		if err := audit.Log(ctx, tx, audit.Entry{ActorID: userID, Action: audit.AccountDelete,
			Detail: map[string]any{"workspaces_deleted": workspaces}}); err != nil {
			return err
		}
		// Everything else references users with ON DELETE CASCADE.
		_, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
		return err
	})
	return workspaces, err
}

func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := h.cfg.Auth(w, r, true)
	if !ok {
		return
	}
	if !h.deleteRL.Allow(id.UserID) {
		tooMany(w)
		return
	}
	var in struct {
		ConfirmEmail string `json:"confirm_email"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if !strings.EqualFold(strings.TrimSpace(in.ConfirmEmail), id.Email) {
		jsonError(w, http.StatusBadRequest, "Type your account's email address to confirm.")
		return
	}
	n, err := Delete(r.Context(), h.db, id.UserID)
	switch {
	case errors.Is(err, ErrSharedWorkspaces):
		jsonError(w, http.StatusConflict, "You own workspaces that other people use. Remove their members or delete those workspaces first.")
		return
	case err != nil:
		h.cfg.Log.Error("delete account", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	h.cfg.Log.Info("account deleted", "user_id", id.UserID, "workspaces_deleted", n)
	if h.cfg.ClearSession != nil {
		h.cfg.ClearSession(w)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleExport streams the account's data. Workspace notes belong to their
// workspace and export from the app; the export lists memberships.
func (h *Handler) handleExport(w http.ResponseWriter, r *http.Request) {
	id, ok := h.cfg.Auth(w, r, false)
	if !ok {
		return
	}
	if !h.exportRL.Allow(id.UserID) {
		tooMany(w)
		return
	}
	ctx := r.Context()
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		h.cfg.Log.Error("export account", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	defer tx.Rollback(ctx)

	var acct struct {
		Email     string    `json:"email"`
		Name      string    `json:"name"`
		Google    bool      `json:"google_linked"`
		CreatedAt time.Time `json:"created_at"`
	}
	if err := tx.QueryRow(ctx, `SELECT email, name, google_sub IS NOT NULL, created_at FROM users WHERE id = $1`, id.UserID).
		Scan(&acct.Email, &acct.Name, &acct.Google, &acct.CreatedAt); err != nil {
		h.cfg.Log.Error("export account", "err", err)
		jsonError(w, http.StatusInternalServerError, "something went wrong")
		return
	}
	sections := []struct{ key, query string }{
		{"devices", `SELECT device_name, created_at, last_seen_at, revoked_at FROM devices WHERE user_id = $1 ORDER BY created_at`},
		{"subscriptions", `SELECT plan, period, starts_at, ends_at, canceled_at, source, note FROM subscriptions WHERE user_id = $1 ORDER BY starts_at`},
		{"workspaces", `SELECT w.name, m.role, w.plan, m.created_at AS joined_at FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
			WHERE m.user_id = $1 ORDER BY m.created_at`},
		{"share_links", `SELECT slug, note_id, workspace_id, noindex, created_at, revoked_at FROM share_links WHERE user_id = $1 ORDER BY created_at`},
		{"sites", `SELECT name, hint AS token_hint, hook_url, hook_branch, created_at, last_used_at FROM sites WHERE user_id = $1 ORDER BY created_at`},
		{"articles", `SELECT s.name AS site, a.workspace_id::text, a.note_id, a.slug, a.title, a.description, a.cover, a.content_md, a.tags,
			to_char(a.published_on, 'YYYY-MM-DD') AS published_on, a.updated_at
			FROM articles a JOIN sites s ON s.id = a.site_id WHERE a.user_id = $1 ORDER BY a.published_on`},
		{"mcp_tokens", `SELECT name, scope, hint, created_at, expires_at, last_used_at, revoked_at FROM mcp_tokens WHERE user_id = $1 ORDER BY created_at`},
		{"notes", `SELECT id, title, content_md, is_pinned, is_trashed, updated_at, version FROM notes
			WHERE user_id = $1 AND deleted_at IS NULL ORDER BY updated_at`},
		{"note_history", `SELECT note_id, title, content_md, version, updated_at, saved_at, reason FROM note_history
			WHERE user_id = $1 ORDER BY saved_at`},
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="shazydoc-export.json"`)
	head, _ := json.Marshal(map[string]any{"format": "shazydoc-account-export", "version": 1, "exported_at": time.Now().UTC(), "account": acct})
	_, _ = w.Write(head[:len(head)-1]) // leave the object open
	for _, s := range sections {
		if err := writeRows(ctx, w, tx, s.key, s.query, id.UserID); err != nil {
			// Headers are gone; end with a broken document rather than a
			// silently partial one.
			h.cfg.Log.Error("export account", "section", s.key, "err", err)
			return
		}
	}
	_, _ = io.WriteString(w, "}\n")
}

// writeRows writes ,"key":[{...},...] one row at a time.
func writeRows(ctx context.Context, w io.Writer, tx pgx.Tx, key, query, userID string) error {
	rows, err := tx.Query(ctx, query, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	k, _ := json.Marshal(key)
	if _, err := w.Write(append(append([]byte(","), k...), ":["...)); err != nil {
		return err
	}
	cols := rows.FieldDescriptions()
	first := true
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return err
		}
		obj := make(map[string]any, len(cols))
		for i, c := range cols {
			obj[c.Name] = vals[i]
		}
		b, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		if !first {
			b = append([]byte(","), b...)
		}
		first = false
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = io.WriteString(w, "]")
	return err
}
