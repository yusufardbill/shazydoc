package notesync

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Time is a timestamp in the same form as JavaScript's toISOString
// (milliseconds, UTC), so the app can compare and sort the strings.
type Time struct{ time.Time }

const jsLayout = "2006-01-02T15:04:05.000Z"

func (t Time) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Format(jsLayout) + `"`), nil
}

func (t *Time) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" {
		return nil
	}
	if len(s) < 2 || len(s) > 42 || s[0] != '"' || s[len(s)-1] != '"' {
		return errors.New("invalid time")
	}
	v, err := time.Parse(time.RFC3339Nano, s[1:len(s)-1])
	if err != nil {
		return err
	}
	t.Time = v.UTC().Truncate(time.Millisecond)
	return nil
}

// Note has the 10 fields of docs/0002 §3A.
type Note struct {
	ID          string  `json:"id"`
	WorkspaceID *string `json:"workspace_id"`
	Title       string  `json:"title"`
	Snippet     string  `json:"snippet"`
	ContentMD   string  `json:"content_md"`
	IsPinned    bool    `json:"is_pinned"`
	IsTrashed   bool    `json:"is_trashed"`
	UpdatedAt   Time    `json:"updated_at"`
	DeletedAt   *Time   `json:"deleted_at"`
	Version     int     `json:"version"`
}

// Change is a note the client pushes, with the server version its edit
// started from (0 for a note the server hasn't seen).
type Change struct {
	Note
	BaseVersion int `json:"base_version"`
}

// Result statuses.
const (
	Applied   = "applied"    // the client's version is now the server's
	ServerWon = "server_won" // conflict, the server's copy is newer; Note is that copy
	Rejected  = "rejected"   // not stored; Error says why
)

// Result is the outcome for one pushed note.
type Result struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Conflict bool   `json:"conflict,omitempty"`
	Error    string `json:"error,omitempty"`
	Note     *Note  `json:"note,omitempty"`
}

// Usage is what counts toward the quotas.
type Usage struct {
	Bytes int64 `json:"bytes"`
	Notes int   `json:"notes"`
}

// Store holds the SQL. Every query is scoped to one user_id.
type Store struct {
	db       *pgxpool.Pool
	maxBytes int64 // MaxTotalBytes; smaller in tests
	maxNotes int   // MaxNotes
	pageSize int   // pullPageNotes
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// Usage counts the user's live notes and their content size.
func (st *Store) Usage(ctx context.Context, userID string) (Usage, error) {
	return usage(ctx, st.db, userID)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func usage(ctx context.Context, q querier, userID string) (Usage, error) {
	var u Usage
	err := q.QueryRow(ctx, `SELECT coalesce(sum(octet_length(content_md)), 0), count(*)
		FROM notes WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&u.Bytes, &u.Notes)
	return u, err
}

const noteCols = `id, workspace_id::text, title, snippet, content_md, is_pinned, is_trashed, updated_at, deleted_at, version`

func scanNote(row pgx.Row, extra ...any) (Note, error) {
	var n Note
	var deleted *time.Time
	dest := append([]any{&n.ID, &n.WorkspaceID, &n.Title, &n.Snippet, &n.ContentMD, &n.IsPinned, &n.IsTrashed,
		&n.UpdatedAt.Time, &deleted, &n.Version}, extra...)
	if err := row.Scan(dest...); err != nil {
		return n, err
	}
	n.UpdatedAt.Time = n.UpdatedAt.UTC()
	if deleted != nil {
		n.DeletedAt = &Time{deleted.UTC()}
	}
	return n, nil
}

// Pull returns the user's notes changed after cursor, oldest change first,
// with the cursor for the next call. Tombstones are included so deletes sync.
func (st *Store) Pull(ctx context.Context, userID string, cursor int64) ([]Note, int64, bool, error) {
	rows, err := st.db.Query(ctx, `SELECT `+noteCols+`, seq FROM notes
		WHERE user_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`, userID, cursor, st.pageSize+1)
	if err != nil {
		return nil, cursor, false, err
	}
	defer rows.Close()
	var notes []Note
	size := 0
	more := false
	for rows.Next() {
		if len(notes) == st.pageSize || (len(notes) > 0 && size >= pullPageBytes) {
			more = true
			break
		}
		var seq int64
		n, err := scanNote(rows, &seq)
		if err != nil {
			return nil, cursor, false, err
		}
		notes = append(notes, n)
		size += len(n.ContentMD)
		cursor = seq
	}
	return notes, cursor, more, rows.Err()
}

// validate checks and normalizes a pushed note. It returns a message for
// the client when the note can't be stored.
func validate(c *Change, now time.Time) string {
	switch {
	case !idRe.MatchString(c.ID):
		return "invalid note id"
	case c.Version < 1 || c.BaseVersion < 0:
		return "invalid version"
	case c.UpdatedAt.IsZero():
		return "invalid updated_at"
	case len(c.ContentMD) > MaxNoteBytes:
		return "This note is too large to sync (max 3 MB)."
	case len(c.Title) > maxTitleBytes || len(c.Snippet) > maxSnipBytes:
		return "invalid title"
	}
	for _, s := range []string{c.ContentMD, c.Title, c.Snippet} {
		// PostgreSQL text can't hold NUL.
		if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
			return "invalid text"
		}
	}
	// A clock running ahead must not win every future conflict.
	if c.UpdatedAt.After(now) {
		c.UpdatedAt.Time = now
	}
	c.WorkspaceID = nil // workspaces come in M4
	if c.DeletedAt != nil {
		if c.DeletedAt.After(now) {
			c.DeletedAt.Time = now
		}
		c.ContentMD, c.Title, c.Snippet, c.IsPinned = "", "", "", false
	}
	return ""
}

// incomingWins is last-write-wins (docs/0002 §3D): newer updated_at, then
// higher version; on a full tie the existing copy is kept.
func incomingWins(in, ex Note) bool {
	if !in.UpdatedAt.Equal(ex.UpdatedAt.Time) {
		return in.UpdatedAt.After(ex.UpdatedAt.Time)
	}
	return in.Version > ex.Version
}

// Push applies changes for one user in one transaction. Writes for a user
// are serialized with an advisory lock, which also keeps seq in commit order
// for Pull.
func (st *Store) Push(ctx context.Context, userID string, changes []Change, now time.Time) ([]Result, error) {
	now = now.UTC().Truncate(time.Millisecond)
	results := make([]Result, 0, len(changes))
	err := pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		results = results[:0]
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('notes:' || $1, 0))`, userID); err != nil {
			return err
		}
		u, err := usage(ctx, tx, userID)
		if err != nil {
			return err
		}
		for i := range changes {
			r, err := st.pushOne(ctx, tx, userID, &changes[i], now, &u)
			if err != nil {
				return err
			}
			results = append(results, r)
		}
		return nil
	})
	return results, err
}

func (st *Store) pushOne(ctx context.Context, tx pgx.Tx, userID string, c *Change, now time.Time, u *Usage) (Result, error) {
	res := Result{ID: c.ID}
	if msg := validate(c, now); msg != "" {
		res.Status, res.Error = Rejected, msg
		return res, nil
	}
	ex, err := scanNote(tx.QueryRow(ctx, `SELECT `+noteCols+` FROM notes WHERE user_id = $1 AND id = $2`, userID, c.ID))
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return res, err
	}

	if found {
		res.Conflict = c.BaseVersion != ex.Version
		if res.Conflict && !incomingWins(c.Note, ex) {
			// The server's copy stays. Keep the client's version in history.
			if c.DeletedAt == nil && c.ContentMD != ex.ContentMD {
				if err := saveHistory(ctx, tx, userID, c.Note); err != nil {
					return res, err
				}
			}
			res.Status, res.Note = ServerWon, &ex
			return res, nil
		}
	}

	// Quotas only stop changes that grow usage, so shrinking or deleting
	// always works.
	newLive := c.DeletedAt == nil
	oldLive := found && ex.DeletedAt == nil
	addBytes := int64(0)
	if newLive {
		addBytes += int64(len(c.ContentMD))
	}
	if oldLive {
		addBytes -= int64(len(ex.ContentMD))
	}
	addNotes := 0
	if newLive && !oldLive {
		addNotes = 1
	} else if oldLive && !newLive {
		addNotes = -1
	}
	if addNotes > 0 && u.Notes+addNotes > st.maxNotes {
		res.Status, res.Error = Rejected, "You've reached the limit of synced notes."
		return res, nil
	}
	if addBytes > 0 && u.Bytes+addBytes > st.maxBytes {
		res.Status, res.Error = Rejected, "Your cloud storage is full."
		return res, nil
	}

	version := c.Version
	if found {
		if c.DeletedAt != nil {
			// Deleted forever: drop the old versions too, as the app does.
			if _, err := tx.Exec(ctx, `DELETE FROM note_history WHERE user_id = $1 AND note_id = $2`, userID, c.ID); err != nil {
				return res, err
			}
		}
		if res.Conflict && ex.DeletedAt == nil && ex.ContentMD != c.ContentMD {
			if err := saveHistory(ctx, tx, userID, ex); err != nil {
				return res, err
			}
		}
		version = max(c.Version, ex.Version+1)
	}
	var deleted *time.Time
	if c.DeletedAt != nil {
		deleted = &c.DeletedAt.Time
	}
	n, err := scanNote(tx.QueryRow(ctx, `INSERT INTO notes (user_id, id, title, snippet, content_md, is_pinned, is_trashed, updated_at, deleted_at, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (user_id, id) DO UPDATE SET
			title = EXCLUDED.title, snippet = EXCLUDED.snippet, content_md = EXCLUDED.content_md,
			is_pinned = EXCLUDED.is_pinned, is_trashed = EXCLUDED.is_trashed, updated_at = EXCLUDED.updated_at,
			deleted_at = EXCLUDED.deleted_at, version = EXCLUDED.version, seq = nextval('notes_seq')
		RETURNING `+noteCols,
		userID, c.ID, c.Title, c.Snippet, c.ContentMD, c.IsPinned, c.IsTrashed, c.UpdatedAt.Time, deleted, version))
	if err != nil {
		return res, err
	}
	u.Bytes += addBytes
	u.Notes += addNotes
	res.Status, res.Note = Applied, &n
	return res, nil
}

// saveHistory keeps a losing version, and only the newest historyKeep per note.
func saveHistory(ctx context.Context, tx pgx.Tx, userID string, n Note) error {
	_, err := tx.Exec(ctx, `INSERT INTO note_history (user_id, note_id, title, content_md, version, updated_at, reason)
		VALUES ($1, $2, $3, $4, $5, $6, 'conflict')`, userID, n.ID, n.Title, n.ContentMD, n.Version, n.UpdatedAt.Time)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM note_history WHERE user_id = $1 AND note_id = $2 AND id NOT IN (
		SELECT id FROM note_history WHERE user_id = $1 AND note_id = $2 ORDER BY saved_at DESC, id LIMIT $3)`,
		userID, n.ID, historyKeep)
	return err
}

// History returns the saved versions of one of the user's notes, newest first.
func (st *Store) History(ctx context.Context, userID, noteID string) ([]HistoryEntry, error) {
	rows, err := st.db.Query(ctx, `SELECT id::text, note_id, title, content_md, version, updated_at, saved_at, reason
		FROM note_history WHERE user_id = $1 AND note_id = $2 ORDER BY saved_at DESC, id`, userID, noteID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (HistoryEntry, error) {
		var h HistoryEntry
		err := r.Scan(&h.ID, &h.NoteID, &h.Title, &h.ContentMD, &h.Version, &h.UpdatedAt.Time, &h.SavedAt.Time, &h.Reason)
		return h, err
	})
}

// HistoryEntry is a row of note_history, shaped like the app's history store.
type HistoryEntry struct {
	ID        string `json:"id"`
	NoteID    string `json:"note_id"`
	Title     string `json:"title"`
	ContentMD string `json:"content_md"`
	Version   int    `json:"version"`
	UpdatedAt Time   `json:"updated_at"`
	SavedAt   Time   `json:"saved_at"`
	Reason    string `json:"reason"`
}
