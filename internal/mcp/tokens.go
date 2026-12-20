package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/identity"
)

// Token limits.
const (
	tokenPrefix     = "shz_mcp_"
	MaxActiveTokens = 5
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
	Hint       string     `json:"hint"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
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
	errTooManyTokens = errors.New("You can have up to 5 active tokens. Revoke one first.")
	errTokenGone     = errors.New("This token doesn't exist or was already revoked.")
)

func (h *Handler) listTokens(ctx context.Context, userID string, now time.Time) ([]Token, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, name, scope, hint, created_at, expires_at, last_used_at
		FROM mcp_tokens WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2
		ORDER BY created_at DESC`, userID, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Token, error) {
		var t Token
		err := r.Scan(&t.ID, &t.Name, &t.Scope, &t.Hint, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt)
		return t, err
	})
}

// insertToken stores a new token's hash. The caller holds the user's lock.
func insertToken(ctx context.Context, tx pgx.Tx, userID, name string, now, expires time.Time) (Token, string, error) {
	tok, hash := newToken()
	t := Token{Name: name, Scope: "read", Hint: tok[len(tok)-4:], CreatedAt: now, ExpiresAt: expires}
	err := tx.QueryRow(ctx, `INSERT INTO mcp_tokens (user_id, name, token_hash, hint, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`, userID, name, hash, t.Hint, now, expires).Scan(&t.ID)
	return t, tok, err
}

func lockUser(ctx context.Context, tx pgx.Tx, userID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('mcp_tokens:' || $1, 0))`, userID)
	return err
}

func (h *Handler) createToken(ctx context.Context, userID, name string, days int, now time.Time) (Token, string, error) {
	var t Token
	var tok string
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM mcp_tokens WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2`,
			userID, now).Scan(&active); err != nil {
			return err
		}
		if active >= MaxActiveTokens {
			return errTooManyTokens
		}
		var err error
		if t, tok, err = insertToken(ctx, tx, userID, name, now, now.AddDate(0, 0, days)); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{ActorID: userID, Action: audit.MCPTokenCreate,
			Detail: map[string]any{"token_id": t.ID, "days": days}})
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
		err := tx.QueryRow(ctx, `UPDATE mcp_tokens SET revoked_at = $3
			WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > $3
			RETURNING name, created_at, expires_at`, id, userID, now).Scan(&name, &created, &expires)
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
		if t, tok, err = insertToken(ctx, tx, userID, name, now, now.Add(life)); err != nil {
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
}

// lookup returns the live token's owner. It records use at most once a
// minute, so reads don't turn into a write per call.
func (h *Handler) lookup(ctx context.Context, tok string, now time.Time) (tokenOwner, bool, error) {
	var o tokenOwner
	if !wellFormed(tok) {
		return o, false, nil
	}
	err := h.db.QueryRow(ctx, `SELECT t.id::text, u.id::text, u.email FROM mcp_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = $1 AND t.revoked_at IS NULL AND t.expires_at > $2 AND t.scope = 'read'`,
		hashToken(tok), now).Scan(&o.TokenID, &o.User.UserID, &o.User.Email)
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

func (h *Handler) entitled(w http.ResponseWriter, r *http.Request, id identity.Identity) bool {
	ok, err := h.cfg.CanSync(r.Context(), id)
	if err != nil {
		h.fail(w, "mcp entitlement", err)
		return false
	}
	if !ok {
		jsonError(w, http.StatusForbidden, "AI access (MCP) needs a plan with cloud sync.")
		return false
	}
	return true
}

func (h *Handler) tokenError(w http.ResponseWriter, what string, err error) {
	switch err {
	case errTooManyTokens:
		jsonError(w, http.StatusConflict, err.Error())
	case errTokenGone:
		jsonError(w, http.StatusNotFound, err.Error())
	default:
		h.fail(w, what, err)
	}
}

func (h *Handler) handleListTokens(w http.ResponseWriter, r *http.Request) {
	id, ok := h.tokenCaller(w, r, false)
	if !ok {
		return
	}
	enabled, err := h.cfg.CanSync(r.Context(), id)
	if err != nil {
		h.fail(w, "mcp entitlement", err)
		return
	}
	tokens, err := h.listTokens(r.Context(), id.UserID, h.now())
	if err != nil {
		h.fail(w, "list mcp tokens", err)
		return
	}
	if tokens == nil {
		tokens = []Token{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled, "tokens": tokens, "endpoint": h.cfg.PublicURL + "/mcp"})
}

func (h *Handler) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	id, ok := h.tokenCaller(w, r, true)
	if !ok {
		return
	}
	var in struct {
		Name string `json:"name"`
		Days int    `json:"days"`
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
	if !h.entitled(w, r, id) {
		return
	}
	t, tok, err := h.createToken(r.Context(), id.UserID, name, in.Days, h.now())
	if err != nil {
		h.tokenError(w, "create mcp token", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": t, "secret": tok})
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
	if !h.entitled(w, r, id) {
		return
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
