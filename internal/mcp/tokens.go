package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/identity"
)

// Token limits.
const (
	tokenPrefix     = "shz_mcp_"
	MaxActiveTokens = 10
	maxTokenName    = 60
)

// Lifetimes the Account drawer offers, in days.
var allowedDays = map[int]bool{7: true, 30: true, 90: true, 365: true}

// Token is a personal MCP token as listed in the Account drawer. The token
// itself is never stored or listed; Hint is its last 4 characters.
type Token struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scope      string     `json:"scope"`
	Workspace  *string    `json:"workspace_id"`
	Lens       string     `json:"lens"`
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	// App is set for a grant an app got by signing in (OAuth): its name.
	// Such a token renews itself while the app uses it and can't be rotated.
	App string `json:"app,omitempty"`
	// Workspaces is what such an app may do per workspace: read or propose.
	// A workspace that isn't in it is off.
	Workspaces map[string]string `json:"workspaces,omitempty"`
}

// newToken returns a token with 256 bits of randomness and its hash.
func newToken() (string, []byte) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	tok := tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return tok, hashToken(tok)
}

func hashToken(tok string) []byte {
	sum := sha256.Sum256([]byte(tok))
	return sum[:]
}

// wellFormed rejects anything that can't be one of our tokens before it
// reaches the database.
func wellFormed(tok string) bool {
	if !strings.HasPrefix(tok, tokenPrefix) || len(tok) != len(tokenPrefix)+43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(tok[len(tokenPrefix):])
	return err == nil
}

var (
	errNoWorkspace   = errors.New("You're not a member of that workspace.")
	errDeveloperRole = errors.New("Developer tokens are for workspace owners and editors.")
	errFreePlan      = errors.New("This workspace's plan doesn't include AI access.")
	errTooManyTokens = errors.New("You can have up to 10 active tokens. Revoke one first.")
	errTokenGone     = errors.New("This token doesn't exist or was already revoked.")
)

func (h *Handler) listTokens(ctx context.Context, userID string, now time.Time) ([]Token, error) {
	rows, err := h.db.Query(ctx, `SELECT t.id::text, t.name, t.scope, t.workspace_id::text, t.lens, t.hint, t.created_at, t.expires_at,
		t.last_used_at, coalesce(c.client_name, ''),
		coalesce((SELECT jsonb_object_agg(a.workspace_id, a.access) FROM mcp_workspace_access a WHERE a.token_id = t.id), '{}')
		FROM mcp_tokens t LEFT JOIN oauth_clients c ON c.id = t.oauth_client_id
		WHERE t.user_id = $1 AND t.revoked_at IS NULL AND t.expires_at > $2
		ORDER BY t.created_at DESC`, userID, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Token, error) {
		var t Token
		err := r.Scan(&t.ID, &t.Name, &t.Scope, &t.Workspace, &t.Lens, &t.Hint, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.App, &t.Workspaces)
		return t, err
	})
}

// insertToken stores a new token's hash. The caller holds the user's lock.
// Workspace tokens (feedback, developer) carry the workspace and the
// member's lens; a personal token (read or write) carries neither.
func insertToken(ctx context.Context, tx pgx.Tx, userID, name string, b binding, now, expires time.Time) (Token, string, error) {
	tok, hash := newToken()
	t := Token{Name: name, Scope: b.scope, Workspace: b.workspace, Lens: b.lens, Hint: tok[len(tok)-4:], CreatedAt: now, ExpiresAt: expires}
	err := tx.QueryRow(ctx, `INSERT INTO mcp_tokens (user_id, name, token_hash, hint, created_at, expires_at, scope, workspace_id, lens)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
		userID, name, hash, t.Hint, now, expires, b.scope, b.workspace, b.lens).Scan(&t.ID)
	return t, tok, err
}

// binding is what a token is bound to besides its user.
type binding struct {
	scope     string
	workspace *string
	lens      string
	limit     int // most active personal tokens the plan allows; 0 is no plan limit
}

// planLimitError is a limit that the account's plan sets.
type planLimitError string

func (e planLimitError) Error() string { return string(e) }

func planTokenError(n int) error {
	if n == 1 {
		return planLimitError("Your plan includes 1 personal AI token. Revoke it first, or upgrade for more.")
	}
	return planLimitError(fmt.Sprintf("Your plan includes %d personal AI tokens. Revoke one first, or upgrade for more.", n))
}

var personal = binding{scope: "read"}

// memberOf returns the caller's role and lens in a workspace whose plan is
// not free.
func memberOf(ctx context.Context, tx pgx.Tx, wsID, userID string) (role, lens string, err error) {
	var plan string
	err = tx.QueryRow(ctx, `SELECT m.role, m.lens, w.plan FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.workspace_id = $1 AND m.user_id = $2`, wsID, userID).Scan(&role, &lens, &plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", errNoWorkspace
	}
	if err == nil && plan == "free" {
		err = errFreePlan
	}
	return role, lens, err
}

func lockUser(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('mcp_tokens:' || $1, 0))`, userID)
	return err
}

// roomForToken checks, under the user's lock, that one more active token
// fits: at most MaxActiveTokens in all, and at most limit personal ones
// (0 is no plan limit). An OAuth grant counts as a personal token.
func roomForToken(ctx context.Context, tx pgx.Tx, userID string, limit int, now time.Time) error {
	var active, personal int
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE workspace_id IS NULL)
		FROM mcp_tokens WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2`,
		userID, now).Scan(&active, &personal); err != nil {
		return err
	}
	if active >= MaxActiveTokens {
		return errTooManyTokens
	}
	if limit > 0 && personal >= limit {
		return planTokenError(limit)
	}
	return nil
}

func (h *Handler) createToken(ctx context.Context, userID, name string, b binding, days int, now time.Time) (Token, string, error) {
	var t Token
	var tok string
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		if err := roomForToken(ctx, tx, userID, b.limit, now); err != nil {
			return err
		}
		if b.workspace != nil {
			// The membership is read again under the lock, so a lens or role
			// change can't race the new token.
			role, lens, err := memberOf(ctx, tx, *b.workspace, userID)
			if err != nil {
				return err
			}
			if b.scope == "developer" && role == "viewer" {
				return errDeveloperRole
			}
			b.lens = lens
		}
		var err error
		if t, tok, err = insertToken(ctx, tx, userID, name, b, now, now.AddDate(0, 0, days)); err != nil {
			return err
		}
		e := audit.Entry{ActorID: userID, Action: audit.MCPTokenCreate,
			Detail: map[string]any{"token_id": t.ID, "days": days, "scope": b.scope, "lens": b.lens}}
		if b.workspace != nil {
			e.WorkspaceID = *b.workspace
		}
		return audit.Log(ctx, tx, e)
	})
	return t, tok, err
}

// rotateToken revokes a token and issues a new one with the same name and
// lifetime, in one step.
func (h *Handler) rotateToken(ctx context.Context, userID, id string, now time.Time) (Token, string, error) {
	var t Token
	var tok string
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		var name string
		var created, expires time.Time
		var b binding
		err := tx.QueryRow(ctx, `UPDATE mcp_tokens SET revoked_at = $3
			WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > $3 AND oauth_client_id IS NULL
			RETURNING name, created_at, expires_at, scope, workspace_id::text, lens`, id, userID, now).
			Scan(&name, &created, &expires, &b.scope, &b.workspace, &b.lens)
		if errors.Is(err, pgx.ErrNoRows) {
			return errTokenGone
		}
		if err != nil {
			return err
		}
		life := expires.Sub(created)
		if life > 366*24*time.Hour {
			life = 366 * 24 * time.Hour
		}
		if b.workspace != nil {
			role, lens, err := memberOf(ctx, tx, *b.workspace, userID)
			if err != nil {
				return err
			}
			if b.scope == "developer" && role == "viewer" {
				return errDeveloperRole
			}
			b.lens = lens
		}
		if t, tok, err = insertToken(ctx, tx, userID, name, b, now, now.Add(life)); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{ActorID: userID, Action: audit.MCPTokenRotate,
			Detail: map[string]any{"old_token_id": id, "token_id": t.ID}})
	})
	return t, tok, err
}

func (h *Handler) revokeToken(ctx context.Context, userID, id string, now time.Time) error {
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE mcp_tokens SET revoked_at = $3 WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`,
			id, userID, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errTokenGone
		}
		return audit.Log(ctx, tx, audit.Entry{ActorID: userID, Action: audit.MCPTokenRevoke, Detail: map[string]any{"token_id": id}})
	})
}

// tokenOwner is who a bearer token acts for.
type tokenOwner struct {
	TokenID string
	User    identity.Identity
	Write   bool // a "write" token: may create and edit notes
	Propose bool // a "propose" token: suggestions go to the user's review queue
	quota   billing.Quota
	// App is set for an app that signed in (OAuth). Only those reach
	// workspaces, through spaces.
	App    bool
	spaces []space
}

// lookup returns the live token's owner. It records use at most once a
// minute, so reads don't turn into a write per call.
func (h *Handler) lookup(ctx context.Context, tok string, now time.Time) (tokenOwner, bool, error) {
	var o tokenOwner
	if !wellFormed(tok) {
		return o, false, nil
	}
	var scope string
	err := h.db.QueryRow(ctx, `SELECT t.id::text, u.id::text, u.email, t.scope, t.oauth_client_id IS NOT NULL FROM mcp_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND t.revoked_at IS NULL AND t.expires_at > $2 AND t.scope IN ('read', 'write', 'propose')
		AND (t.access_expires_at IS NULL OR t.access_expires_at > $2)`,
		hashToken(tok), now).Scan(&o.TokenID, &o.User.UserID, &o.User.Email, &scope, &o.App)
	o.Write, o.Propose = scope == "write", scope == "propose"
	if errors.Is(err, pgx.ErrNoRows) {
		return o, false, nil
	}
	if err != nil {
		return o, false, err
	}
	_, err = h.db.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = $2
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $3)`, o.TokenID, now, now.Add(-time.Minute))
	return o, true, err
}

// ---------- /api/mcp/tokens (Account drawer, session auth) ----------

func (h *Handler) tokenCaller(w http.ResponseWriter, r *http.Request, mutation bool) (identity.Identity, bool) {
	id, ok := h.cfg.Auth(w, r, mutation)
	if !ok {
		return id, false
	}
	if !h.manageRL.Allow(id.UserID) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "Too many requests. Try again in a minute.")
		return id, false
	}
	return id, true
}

// entitled returns the caller's quota when its plan has personal MCP, and
// otherwise answers the request.
func (h *Handler) entitled(w http.ResponseWriter, r *http.Request, id identity.Identity) (billing.Quota, bool) {
	q, err := h.cfg.Quota(r.Context(), id)
	if err != nil {
		h.fail(w, "mcp entitlement", err)
		return q, false
	}
	if q.Notes == 0 {
		jsonError(w, http.StatusForbidden, "AI access (MCP) needs a plan with cloud sync.")
		return q, false
	}
	return q, true
}

func (h *Handler) tokenError(w http.ResponseWriter, what string, err error) {
	var pl planLimitError
	if errors.As(err, &pl) {
		jsonError(w, http.StatusConflict, err.Error())
		return
	}
	switch err {
	case errTooManyTokens:
		jsonError(w, http.StatusConflict, err.Error())
	case errTokenGone, errNoWorkspace:
		jsonError(w, http.StatusNotFound, err.Error())
	case errDeveloperRole, errFreePlan, errViewerPropose:
		jsonError(w, http.StatusForbidden, err.Error())
	default:
		h.fail(w, what, err)
	}
}

func (h *Handler) handleListTokens(w http.ResponseWriter, r *http.Request) {
	id, ok := h.tokenCaller(w, r, false)
	if !ok {
		return
	}
	q, err := h.cfg.Quota(r.Context(), id)
	if err != nil {
		h.fail(w, "mcp entitlement", err)
		return
	}
	enabled := q.Notes > 0
	tokens, err := h.listTokens(r.Context(), id.UserID, h.now())
	if err != nil {
		h.fail(w, "list mcp tokens", err)
		return
	}
	if tokens == nil {
		tokens = []Token{}
	}
	limits := map[string]any{"personal_tokens": q.MCPTokens, "calls_per_day": q.MCPCallsPerDay}
	if q.MCPCallsPerDay > 0 {
		now := h.now()
		used, err := h.callsToday(r.Context(), id.UserID, now)
		if err != nil {
			h.fail(w, "mcp calls today", err)
			return
		}
		_, next := utcDay(now)
		limits["calls_today"] = used
		limits["calls_reset_at"] = next
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled, "tokens": tokens, "endpoint": h.cfg.PublicURL + "/mcp",
		"limits": limits, "oauth": h.oauthOn(),
		"endpoints": map[string]string{"read": h.cfg.PublicURL + "/mcp", "write": h.cfg.PublicURL + "/mcp", "propose": h.cfg.PublicURL + "/mcp", "feedback": h.cfg.PublicURL + "/mcp/feedback",
			"developer": h.cfg.PublicURL + "/mcp/developer", "feed": h.cfg.PublicURL + "/feed"}})
}

func (h *Handler) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	id, ok := h.tokenCaller(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Name        string `json:"name"`
		Days        int    `json:"days"`
		Scope       string `json:"scope"`
		WorkspaceID string `json:"workspace_id"`
	}
	if !decode(w, r, &in, 4<<10) {
		return
	}
	name := strings.Join(strings.Fields(in.Name), " ")
	if name == "" || utf8.RuneCountInString(name) > maxTokenName || !utf8.ValidString(name) {
		jsonError(w, http.StatusBadRequest, "Name the token (up to 60 characters), for example the app that uses it.")
		return
	}
	if !allowedDays[in.Days] {
		jsonError(w, http.StatusBadRequest, "Pick an expiry of 7, 30, 90 or 365 days.")
		return
	}
	b := personal
	switch in.Scope {
	case "", "read", "write", "propose":
		if in.WorkspaceID != "" {
			jsonError(w, http.StatusBadRequest, "Personal tokens aren't tied to a workspace.")
			return
		}
		if in.Scope != "" {
			b = binding{scope: in.Scope}
		}
		// Personal notes need the account's own sync plan; workspace tokens
		// go by the workspace's plan instead.
		q, ok := h.entitled(w, r, id)
		if !ok {
			return
		}
		b.limit = q.MCPTokens
	case "feedback", "developer":
		if h.cfg.AI == nil {
			jsonError(w, http.StatusNotFound, "Workspace AI access isn't turned on here.")
			return
		}
		if !uuidRe.MatchString(in.WorkspaceID) {
			jsonError(w, http.StatusBadRequest, "Pick the workspace this token reads.")
			return
		}
		ws := in.WorkspaceID
		b = binding{scope: in.Scope, workspace: &ws}
	default:
		jsonError(w, http.StatusBadRequest, "Scope is read, write, propose, feedback or developer.")
		return
	}
	t, tok, err := h.createToken(r.Context(), id.UserID, name, b, in.Days, h.now())
	if err != nil {
		h.tokenError(w, "create mcp token", err)
		return
	}
	out := map[string]any{"token": t, "secret": tok}
	if b.scope == "feedback" {
		out["feed_url"] = h.cfg.PublicURL + "/feed/" + tok
	}
	writeJSON(w, http.StatusCreated, out)
}

func (h *Handler) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	id, ok := h.tokenCaller(w, r, true)
	if !ok {
		return
	}
	tid := r.PathValue("id")
	if !uuidRe.MatchString(tid) {
		jsonError(w, http.StatusNotFound, errTokenGone.Error())
		return
	}
	// Workspace tokens go by the workspace's plan (checked in rotateToken).
	var scope string
	_ = h.db.QueryRow(r.Context(), `SELECT scope FROM mcp_tokens WHERE id = $1 AND user_id = $2`, tid, id.UserID).Scan(&scope)
	if scope == "read" || scope == "write" || scope == "propose" {
		if _, ok := h.entitled(w, r, id); !ok {
			return
		}
	}
	t, tok, err := h.rotateToken(r.Context(), id.UserID, tid, h.now())
	if err != nil {
		h.tokenError(w, "rotate mcp token", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": t, "secret": tok})
}

func (h *Handler) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	id, ok := h.tokenCaller(w, r, true)
	if !ok {
		return
	}
	tid := r.PathValue("id")
	if !uuidRe.MatchString(tid) {
		jsonError(w, http.StatusNotFound, errTokenGone.Error())
		return
	}
	if err := h.revokeToken(r.Context(), id.UserID, tid, h.now()); err != nil {
		h.tokenError(w, "revoke mcp token", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}
