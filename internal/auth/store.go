package auth

import (
	"context"
	"errors"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxDevices is the number of active devices (signed-in browsers) a user may
// have, unless the Service's device limit (the plan) says fewer.
const MaxDevices = 3

// ErrGoogleConflict means the email already belongs to an account linked to
// a different Google account.
var ErrGoogleConflict = errors.New("email is linked to another Google account")

// User is an account.
type User struct {
	ID    string
	Email string
	Name  string
}

// Session is a live (not expired, not revoked) session.
type Session struct {
	User
	DeviceID string // empty while the session waits for a free device slot
	CSRF     string
}

// Pending reports whether the session is waiting for a device slot.
func (s Session) Pending() bool { return s.DeviceID == "" }

// Device is an active signed-in browser.
type Device struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// Store holds the SQL for accounts, sessions, devices and magic links.
type Store struct{ db *pgxpool.Pool }

// NewStore wraps a pool.
func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

// liveDevice is true for a device that isn't revoked and has a live session.
const liveDevice = `d.revoked_at IS NULL AND EXISTS (
	SELECT 1 FROM sessions s WHERE s.device_id = d.id AND s.revoked_at IS NULL AND s.expires_at > now())`

func (st *Store) CreateMagicLink(ctx context.Context, email string, hash []byte, expires time.Time) error {
	_, err := st.db.Exec(ctx, `INSERT INTO magic_links (token_hash, email, expires_at) VALUES ($1, $2, $3)`, hash, email, expires)
	return err
}

// RecentMagicLinks counts links requested for email since t.
func (st *Store) RecentMagicLinks(ctx context.Context, email string, since time.Time) (int, error) {
	var n int
	err := st.db.QueryRow(ctx, `SELECT count(*) FROM magic_links WHERE email = $1 AND created_at > $2`, email, since).Scan(&n)
	return n, err
}

// MagicLinkValid reports whether hash belongs to an unused, unexpired link.
func (st *Store) MagicLinkValid(ctx context.Context, hash []byte) (bool, error) {
	var ok bool
	err := st.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM magic_links
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now())`, hash).Scan(&ok)
	return ok, err
}

// ConsumeMagicLink marks the link used and returns its email. It succeeds at
// most once per link.
func (st *Store) ConsumeMagicLink(ctx context.Context, hash []byte) (string, bool, error) {
	var email string
	err := st.db.QueryRow(ctx, `UPDATE magic_links SET used_at = now()
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now() RETURNING email`, hash).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return email, err == nil, err
}

// UserByEmail returns the user with email, creating the account if needed.
func (st *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	var u User
	err := st.db.QueryRow(ctx, `INSERT INTO users (email) VALUES ($1)
		ON CONFLICT (email) DO UPDATE SET email = EXCLUDED.email
		RETURNING id::text, email, name`, email).Scan(&u.ID, &u.Email, &u.Name)
	return u, err
}

// UserForGoogle finds the user by Google subject, links an existing account
// with the same (verified) email, or creates one.
func (st *Store) UserForGoogle(ctx context.Context, sub, email, name string) (User, error) {
	var u User
	err := pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT id::text, email, name FROM users WHERE google_sub = $1`, sub).Scan(&u.ID, &u.Email, &u.Name)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var linked *string
		err = tx.QueryRow(ctx, `SELECT id::text, email, name, google_sub FROM users WHERE email = $1 FOR UPDATE`, email).
			Scan(&u.ID, &u.Email, &u.Name, &linked)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return tx.QueryRow(ctx, `INSERT INTO users (email, name, google_sub) VALUES ($1, $2, $3)
				RETURNING id::text, email, name`, email, name, sub).Scan(&u.ID, &u.Email, &u.Name)
		case err != nil:
			return err
		case linked != nil:
			return ErrGoogleConflict
		}
		return tx.QueryRow(ctx, `UPDATE users SET google_sub = $2, name = CASE WHEN name = '' THEN $3 ELSE name END
			WHERE id = $1 RETURNING name`, u.ID, sub, name).Scan(&u.Name)
	})
	return u, err
}

// CreateSession starts a session for userID. If the user already has
// maxDevices active devices, the session is created without a device
// (pending) and expires at pendingExpires; it can only list and revoke
// devices until a slot is free.
func (st *Store) CreateSession(ctx context.Context, userID, deviceName string, maxDevices int, hash []byte, csrf string, expires, pendingExpires time.Time) (pending bool, err error) {
	err = pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		deviceID, err := claimDevice(ctx, tx, userID, deviceName, maxDevices)
		if err != nil {
			return err
		}
		if deviceID == nil {
			pending = true
			expires = pendingExpires
		}
		_, err = tx.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, device_id, csrf_token, expires_at)
			VALUES ($1, $2, $3, $4, $5)`, hash, userID, deviceID, csrf, expires)
		return err
	})
	return pending, err
}

// claimDevice creates a device when the user has a free slot. The user row is
// locked so concurrent sign-ins can't pass the limit.
func claimDevice(ctx context.Context, tx pgx.Tx, userID, deviceName string, maxDevices int) (*string, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR UPDATE`, userID); err != nil {
		return nil, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM devices d WHERE d.user_id = $1 AND `+liveDevice, userID).Scan(&n); err != nil {
		return nil, err
	}
	if n >= maxDevices {
		return nil, nil
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO devices (user_id, device_name) VALUES ($1, $2) RETURNING id::text`, userID, deviceName).Scan(&id)
	return &id, err
}

// ActivatePending gives a pending session a device once a slot is free.
func (st *Store) ActivatePending(ctx context.Context, hash []byte, userID, deviceName string, maxDevices int, expires time.Time) (bool, error) {
	activated := false
	err := pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		deviceID, err := claimDevice(ctx, tx, userID, deviceName, maxDevices)
		if err != nil || deviceID == nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE sessions SET device_id = $2, expires_at = $3
			WHERE token_hash = $1 AND device_id IS NULL AND revoked_at IS NULL AND expires_at > now()`, hash, *deviceID, expires)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("session is not pending")
		}
		activated = true
		return nil
	})
	return activated, err
}

// SessionByToken returns the live session for hash.
func (st *Store) SessionByToken(ctx context.Context, hash []byte) (Session, bool, error) {
	var s Session
	var deviceID *string
	err := st.db.QueryRow(ctx, `SELECT u.id::text, u.email, u.name, s.device_id::text, s.csrf_token
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		LEFT JOIN devices d ON d.id = s.device_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()
		  AND (s.device_id IS NULL OR d.revoked_at IS NULL)`, hash).
		Scan(&s.ID, &s.Email, &s.Name, &deviceID, &s.CSRF)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	if deviceID != nil {
		s.DeviceID = *deviceID
	}
	return s, err == nil, err
}

// TouchDevice updates last_seen_at, at most every few minutes.
func (st *Store) TouchDevice(ctx context.Context, deviceID string) error {
	_, err := st.db.Exec(ctx, `UPDATE devices SET last_seen_at = now()
		WHERE id = $1 AND last_seen_at < now() - interval '5 minutes'`, deviceID)
	return err
}

// ListDevices returns the user's active devices, most recently seen first.
func (st *Store) ListDevices(ctx context.Context, userID string) ([]Device, error) {
	rows, err := st.db.Query(ctx, `SELECT d.id::text, d.device_name, d.created_at, d.last_seen_at
		FROM devices d WHERE d.user_id = $1 AND `+liveDevice+` ORDER BY d.last_seen_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Device, error) {
		var d Device
		err := r.Scan(&d.ID, &d.Name, &d.CreatedAt, &d.LastSeenAt)
		return d, err
	})
}

// RevokeDevice revokes one of userID's devices and every session on it.
// It returns false when the device isn't the user's or is already revoked.
func (st *Store) RevokeDevice(ctx context.Context, userID, deviceID string) (bool, error) {
	ok := false
	err := pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE devices SET revoked_at = now()
			WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, deviceID, userID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		ok = true
		if _, err = tx.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE device_id = $1 AND revoked_at IS NULL`, deviceID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{ActorID: userID, Action: audit.DeviceRevoke, Detail: map[string]any{"device_id": deviceID}})
	})
	return ok, err
}

// RevokeSession ends a session (sign out) and frees its device slot.
func (st *Store) RevokeSession(ctx context.Context, hash []byte) error {
	return pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		var deviceID *string
		err := tx.QueryRow(ctx, `UPDATE sessions SET revoked_at = now()
			WHERE token_hash = $1 AND revoked_at IS NULL RETURNING device_id::text`, hash).Scan(&deviceID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && deviceID == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE devices SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, *deviceID)
		return err
	})
}

// Cleanup deletes old links and sessions and retires devices whose sessions
// all expired.
func (st *Store) Cleanup(ctx context.Context) error {
	_, err := st.db.Exec(ctx, `
		DELETE FROM magic_links WHERE expires_at < now() - interval '1 day';
		UPDATE devices d SET revoked_at = now() WHERE d.revoked_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM sessions s WHERE s.device_id = d.id AND s.revoked_at IS NULL AND s.expires_at > now());
		DELETE FROM sessions WHERE expires_at < now() - interval '7 days' OR revoked_at < now() - interval '7 days';
		DELETE FROM devices WHERE revoked_at < now() - interval '30 days';`)
	return err
}
