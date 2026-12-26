package notesync

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/core"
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

// Note has the 10 fields of docs/architecture/stack.md §3A.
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
	// MetaOnly says the text hasn't changed since BaseVersion (a pin, a move
	// to Trash), so the server's text stays whatever version it is at.
	MetaOnly bool `json:"meta_only,omitempty"`
	// RequireBase rejects the change unless the server copy is still at
	// BaseVersion (accepting an AI proposal). Never set by clients.
	RequireBase bool `json:"-"`
	// HistoryReason keeps the replaced server copy in history with this
	// reason even without a conflict (an edit through MCP). Never set by
	// clients.
	HistoryReason string `json:"-"`
}

// HistoryVerified marks the verified version that an edit by a non-owner
// replaced (the note went back to needs_review).
const HistoryVerified = "verified"

// HistoryLargeEdit marks the version a non-owner's edit mostly removed (the
// new text is less than half as long), so the owner can always get it back.
const HistoryLargeEdit = "large_edit"

// HistoryAIEdit marks the version an AI edit replaced: a write through MCP or
// an accepted proposal.
const HistoryAIEdit = "ai_edit"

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
	Kept     bool   `json:"kept,omitempty"` // conflict between two texts; the one that lost is in history
	Error    string `json:"error,omitempty"`
	Limit    bool   `json:"limit,omitempty"` // rejected by a quota; it may sync once there's room
	Note     *Note  `json:"note,omitempty"`
}

// Usage is what counts toward the quotas.
type Usage struct {
	Bytes      int64 `json:"bytes"`
	Notes      int   `json:"notes"`
	ImageBytes int64 `json:"image_bytes"`
}

// Store holds the SQL. Every query is scoped to one user's notes or to one
// workspace's notes, and workspace queries check the caller's membership in
// the same transaction.
type Store struct {
	db       *pgxpool.Pool
	maxBytes int64 // MaxTotalBytes; smaller in tests
	maxNotes int   // MaxNotes
	pageSize int   // pullPageNotes
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// Workspace roles.
const (
	RoleOwner  = "owner"
	RoleEditor = "editor"
	RoleViewer = "viewer"
)

// Errors for workspace scopes. ErrNoAccess covers "no such workspace" too,
// so a caller can't probe which workspaces exist.
var (
	ErrNoAccess  = errors.New("workspace not found")
	ErrReadOnly  = errors.New("view-only access")
	ErrPlanEnded = errors.New("workspace plan ended")
	ErrStaleBase = errors.New("The note changed since this version was made. Read it again.")
)

// verifyLock is Human-Only Verify for non-owners (docs/planning/phase-2.md P2.4): only the
// workspace owner may mark a note verified, turn ai_safe on, or change the
// last_verified date of a verified note. AI proposals go through the same
// check on accept, and are refused earlier too (aidocs).
func verifyLock(old *Note, content string) string {
	next := core.ParseMeta(content)
	prev := core.Meta{Status: core.StatusDraft}
	if old != nil && old.DeletedAt == nil {
		prev = core.ParseMeta(old.ContentMD)
	}
	switch {
	case next.Status == core.StatusVerified && prev.Status != core.StatusVerified:
		return "Only the workspace owner can mark a note verified."
	case next.AISafe && !prev.AISafe:
		return "Only the workspace owner can turn on ai_safe."
	case next.Status == core.StatusVerified && next.LastVerified != prev.LastVerified:
		return "Only the workspace owner can change last_verified."
	}
	return ""
}

// Scope is whose notes a request reads or writes: one user's personal notes,
// or one workspace's notes as seen by a member. Table and column names are
// constants, never input.
type Scope struct {
	notes, history, images, key string
	id                          string // user_id or workspace_id
	userID                      string // the caller
	workspace                   bool
	maxNotes                    int   // the caller's plan quota; 0 is the store's ceiling
	maxBytes                    int64 // likewise
	maxImageBytes               int64 // likewise, for images
}

// WithQuota limits pushes in the scope to the plan quota q.
func (s Scope) WithQuota(q billing.Quota) Scope {
	s.maxNotes, s.maxBytes, s.maxImageBytes = q.Notes, q.Bytes, q.ImageBytes
	return s
}

// Personal is the user's own notes.
func Personal(userID string) Scope {
	return Scope{notes: "notes", history: "note_history", images: "images", key: "user_id", id: userID, userID: userID}
}

// Workspace is a workspace's notes, for userID if they are a member.
func Workspace(workspaceID, userID string) Scope {
	return Scope{notes: "workspace_notes", history: "workspace_note_history", images: "workspace_images", key: "workspace_id",
		id: workspaceID, userID: userID, workspace: true}
}

// role returns the caller's role in the scope's workspace ("" for a personal
// scope). lock holds the membership row until the transaction ends, so a
// member removed meanwhile can't finish a write.
func (s Scope) role(ctx context.Context, tx pgx.Tx, lock bool) (string, error) {
	role, _, _, err := s.access(ctx, tx, lock)
	return role, err
}

// access is role plus the workspace's plan and the member's lens. A
// workspace whose plan ended ("free") is read-only for every member.
func (s Scope) access(ctx context.Context, tx pgx.Tx, lock bool) (role, plan, lens string, err error) {
	if !s.workspace {
		return "", "", "", nil
	}
	q := `SELECT m.role, w.plan, m.lens FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.workspace_id = $1 AND m.user_id = $2`
	if lock {
		q += ` FOR SHARE OF m`
	}
	err = tx.QueryRow(ctx, q, s.id, s.userID).Scan(&role, &plan, &lens)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", ErrNoAccess
	}
	return role, plan, lens, err
}

// viewerPolicy is what a viewer's browser may receive (docs/planning/phase-2.md P2.1,
// zero-trust filtering): verified notes for their lens, with other roles'
// blocks removed on the server.
func viewerPolicy(lens string) core.Policy {
	return core.Policy{Lens: lens, VerifiedOnly: true, StrictRoles: true}
}

// forViewer filters one note for a viewer. A note they can't see goes out as
// a tombstone, so a copy synced before (or before a lens change) is removed.
func forViewer(n Note, lens string) Note {
	if n.DeletedAt != nil {
		return n
	}
	if !core.Visible(core.ParseMeta(n.ContentMD), viewerPolicy(lens)) {
		n.DeletedAt = &Time{n.UpdatedAt.Time}
		n.ContentMD, n.Title, n.Snippet, n.IsPinned = "", "", "", false
		return n
	}
	if filtered := core.FilterLens(n.ContentMD, lens); filtered != n.ContentMD {
		n.ContentMD = filtered
		n.Title, n.Snippet = core.DeriveMeta(filtered)
	}
	return n
}

// read runs fn in a read-only transaction after the membership check.
func (st *Store) read(ctx context.Context, s Scope, fn func(tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, st.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := s.role(ctx, tx, false); err != nil {
			return err
		}
		return fn(tx)
	})
}

// Usage counts the scope's live notes and their content size.
func (st *Store) Usage(ctx context.Context, s Scope) (Usage, error) {
	var u Usage
	err := st.read(ctx, s, func(tx pgx.Tx) error {
		var err error
		u, err = usage(ctx, tx, s)
		return err
	})
	return u, err
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func usage(ctx context.Context, q querier, s Scope) (Usage, error) {
	var u Usage
	err := q.QueryRow(ctx, `SELECT coalesce(sum(octet_length(content_md)), 0), count(*),
		(SELECT coalesce(sum(size), 0) FROM `+s.images+` WHERE `+s.key+` = $1)
		FROM `+s.notes+` WHERE `+s.key+` = $1 AND deleted_at IS NULL`, s.id).Scan(&u.Bytes, &u.Notes, &u.ImageBytes)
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

// Pull returns the scope's notes changed after cursor, oldest change first,
// with the cursor for the next call. Tombstones are included so deletes sync.
// Viewers get notes filtered for their lens (forViewer).
func (st *Store) Pull(ctx context.Context, s Scope, cursor int64) ([]Note, int64, bool, error) {
	var notes []Note
	more := false
	err := pgx.BeginTxFunc(ctx, st.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		role, _, lens, err := s.access(ctx, tx, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+noteCols+`, seq FROM `+s.notes+`
			WHERE `+s.key+` = $1 AND seq > $2 ORDER BY seq LIMIT $3`, s.id, cursor, st.pageSize+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		size := 0
		for rows.Next() {
			if len(notes) == st.pageSize || (len(notes) > 0 && size >= pullPageBytes) {
				more = true
				break
			}
			var seq int64
			n, err := scanNote(rows, &seq)
			if err != nil {
				return err
			}
			if role == RoleViewer {
				n = forViewer(n, lens)
			}
			notes = append(notes, n)
			size += len(n.ContentMD)
			cursor = seq
		}
		return rows.Err()
	})
	if err != nil {
		return nil, cursor, false, err
	}
	return notes, cursor, more, nil
}

// MaxVersion caps the version a client may send. The column is int4, and
// a version near its top would make the server's ex.Version+1 overflow, so
// every later edit or delete of that note failed with a 500.
const MaxVersion = 1 << 30

// validate checks and normalizes a pushed note. It returns a message for
// the client when the note can't be stored.
func validate(c *Change, s Scope, now time.Time) string {
	switch {
	case !idRe.MatchString(c.ID):
		return "invalid note id"
	case c.Version < 1 || c.BaseVersion < 0 || c.Version > MaxVersion || c.BaseVersion > math.MaxInt32:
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
	// The scope decides where a note lives, never the client's field.
	c.WorkspaceID = nil
	if s.workspace {
		c.WorkspaceID = &s.id
	}
	if c.DeletedAt != nil {
		if c.DeletedAt.After(now) {
			c.DeletedAt.Time = now
		}
		c.ContentMD, c.Title, c.Snippet, c.IsPinned = "", "", "", false
	}
	return ""
}

// incomingWins is last-write-wins (docs/architecture/stack.md §3D): newer updated_at, then
// higher version; on a full tie the existing copy is kept.
func incomingWins(in, ex Note) bool {
	if !in.UpdatedAt.Equal(ex.UpdatedAt.Time) {
		return in.UpdatedAt.After(ex.UpdatedAt.Time)
	}
	return in.Version > ex.Version
}

// Push applies changes for one scope in one transaction. Writes for a scope
// are serialized with an advisory lock, which also keeps seq in commit order
// for Pull. A viewer can't push to a workspace (ErrReadOnly).
func (st *Store) Push(ctx context.Context, s Scope, changes []Change, now time.Time) ([]Result, error) {
	now = now.UTC().Truncate(time.Millisecond)
	results := make([]Result, 0, len(changes))
	err := pgx.BeginFunc(ctx, st.db, func(tx pgx.Tx) error {
		results = results[:0]
		role, plan, _, err := s.access(ctx, tx, true)
		if err != nil {
			return err
		}
		if s.workspace && role == RoleViewer {
			return ErrReadOnly
		}
		if s.workspace && plan == "free" {
			return ErrPlanEnded
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || ':' || $2, 0))`, s.notes, s.id); err != nil {
			return err
		}
		u, err := usage(ctx, tx, s)
		if err != nil {
			return err
		}
		for i := range changes {
			r, err := st.pushOne(ctx, tx, s, role, &changes[i], now, &u)
			if err != nil {
				return err
			}
			results = append(results, r)
		}
		return nil
	})
	return results, err
}

func (st *Store) pushOne(ctx context.Context, tx pgx.Tx, s Scope, role string, c *Change, now time.Time, u *Usage) (Result, error) {
	res := Result{ID: c.ID}
	if msg := validate(c, s, now); msg != "" {
		res.Status, res.Error = Rejected, msg
		return res, nil
	}
	if s.workspace && c.DeletedAt != nil && role != RoleOwner {
		res.Status, res.Error = Rejected, "Only the workspace owner can delete notes forever."
		return res, nil
	}
	ex, err := scanNote(tx.QueryRow(ctx, `SELECT `+noteCols+` FROM `+s.notes+` WHERE `+s.key+` = $1 AND id = $2`, s.id, c.ID))
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return res, err
	}

	if c.RequireBase && (!found || c.BaseVersion != ex.Version || ex.DeletedAt != nil) {
		res.Status, res.Error = Rejected, ErrStaleBase.Error()
		return res, nil
	}
	if c.MetaOnly && found && ex.DeletedAt == nil && c.DeletedAt == nil {
		c.Title, c.Snippet, c.ContentMD = ex.Title, ex.Snippet, ex.ContentMD
	}
	staleVerified := false // the edit started from a copy that was verified then
	if s.workspace && role != RoleOwner && c.DeletedAt == nil {
		var old *Note
		if found {
			old = &ex
		}
		msg := verifyLock(old, c.ContentMD)
		if msg != "" && found && c.BaseVersion != ex.Version && core.ParseMeta(c.ContentMD).Status == core.StatusVerified {
			// The note changed since this copy was made, so its "verified" may
			// just be old. Store the edit as needs_review instead of refusing it.
			staleVerified = true
			c.ContentMD = core.SetStatus(c.ContentMD, core.StatusNeedsReview)
			c.Title, c.Snippet = core.DeriveMeta(c.ContentMD)
			msg = verifyLock(old, c.ContentMD)
		}
		if msg != "" {
			res.Status, res.Error = Rejected, msg
			return res, nil
		}
	}

	if found && ex.DeletedAt != nil && c.DeletedAt == nil {
		// Deleted forever always wins: an old copy pushed later (an offline
		// device, a stale tab) never brings the note back, whatever its
		// timestamp or version. Its text isn't kept either; the client drops
		// its copy when it gets the tombstone.
		res.Conflict, res.Status, res.Note = true, ServerWon, &ex
		return res, nil
	}
	if found {
		res.Conflict = c.BaseVersion != ex.Version
		if res.Conflict && !incomingWins(c.Note, ex) {
			// The server's copy stays. Keep the client's version in history.
			if c.DeletedAt == nil && c.ContentMD != ex.ContentMD {
				if err := saveHistory(ctx, tx, s, c.Note, "conflict"); err != nil {
					return res, err
				}
				res.Kept = true
			}
			res.Status, res.Note = ServerWon, &ex
			return res, nil
		}
	}

	// An edit by anyone but the owner sends a verified note back to review
	// until the owner verifies it again, and keeps the verified version in
	// history. That covers AI proposals an editor accepts too.
	reverify := false
	if s.workspace && role != RoleOwner && found && ex.DeletedAt == nil && c.DeletedAt == nil &&
		c.ContentMD != ex.ContentMD && core.ParseMeta(ex.ContentMD).Status == core.StatusVerified {
		reverify = true
		if core.ParseMeta(c.ContentMD).Status == core.StatusVerified {
			c.ContentMD = core.SetStatus(c.ContentMD, core.StatusNeedsReview)
			c.Title, c.Snippet = core.DeriveMeta(c.ContentMD)
		}
	}

	// An edit by anyone but the owner that removes most of a note (or empties
	// it) keeps the old text in history and the audit log, so one bad editor
	// can't wipe a workspace's notes for good.
	largeEdit := s.workspace && role != RoleOwner && found && ex.DeletedAt == nil && c.DeletedAt == nil &&
		ex.ContentMD != "" && len(c.ContentMD) < len(ex.ContentMD)/2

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
	maxNotes, maxBytes := st.maxNotes, st.maxBytes
	planNotes := s.maxNotes > 0 && s.maxNotes < maxNotes
	planBytes := s.maxBytes > 0 && s.maxBytes < maxBytes
	if planNotes {
		maxNotes = s.maxNotes
	}
	if planBytes {
		maxBytes = s.maxBytes
	}
	if addNotes > 0 && u.Notes+addNotes > maxNotes {
		res.Status, res.Error, res.Limit = Rejected, "You've reached the limit of synced notes.", true
		if planNotes {
			res.Error = fmt.Sprintf("Your plan syncs up to %d notes. The ones already synced stay safe; upgrade to sync more.", maxNotes)
		}
		return res, nil
	}
	if addBytes > 0 && u.Bytes+addBytes > maxBytes {
		res.Status, res.Error, res.Limit = Rejected, "Your cloud storage is full.", true
		if planBytes {
			res.Error = fmt.Sprintf("Your plan's %s of cloud storage is full. Synced notes stay safe; upgrade for more room.", sizeText(maxBytes))
		}
		return res, nil
	}

	version := c.Version
	if found {
		if c.DeletedAt != nil {
			// Deleted forever: drop the old versions too, as the app does.
			if _, err := tx.Exec(ctx, `DELETE FROM `+s.history+` WHERE `+s.key+` = $1 AND note_id = $2`, s.id, c.ID); err != nil {
				return res, err
			}
			// Articles published from the note go with it.
			from := `workspace_id IS NULL AND user_id`
			if s.workspace {
				from = `workspace_id`
			}
			if _, err := tx.Exec(ctx, `DELETE FROM articles WHERE `+from+` = $1 AND note_id = $2`, s.id, c.ID); err != nil {
				return res, err
			}
			if s.workspace && ex.DeletedAt == nil {
				if err := audit.Log(ctx, tx, audit.Entry{WorkspaceID: s.id, ActorID: s.userID,
					Action: audit.NoteDeleteForever, Detail: map[string]any{"note_id": c.ID}}); err != nil {
					return res, err
				}
			}
		}
		if ex.DeletedAt == nil && ex.ContentMD != c.ContentMD {
			reason := c.HistoryReason
			if res.Conflict {
				reason = "conflict"
			}
			if reverify {
				reason = HistoryVerified
			}
			if reason == "" && largeEdit {
				reason = HistoryLargeEdit
			}
			if reason != "" {
				if err := saveHistory(ctx, tx, s, ex, reason); err != nil {
					return res, err
				}
			}
			res.Kept = res.Conflict && c.DeletedAt == nil
			if res.Kept && staleVerified {
				// Someone who kept typing while the server sent their first edit
				// back to review replaces their own text: no conflict to report.
				var mine bool
				if err := tx.QueryRow(ctx, `SELECT coalesce(updated_by = $3, false) FROM `+s.notes+` WHERE `+s.key+` = $1 AND id = $2`,
					s.id, c.ID, s.userID).Scan(&mine); err != nil {
					return res, err
				}
				res.Kept = !mine
			}
			if largeEdit && !res.Conflict {
				if err := audit.Log(ctx, tx, audit.Entry{WorkspaceID: s.id, ActorID: s.userID,
					Action: audit.NoteLargeEdit, Detail: map[string]any{"note_id": c.ID, "title": ex.Title,
						"before_bytes": len(ex.ContentMD), "after_bytes": len(c.ContentMD)}}); err != nil {
					return res, err
				}
			}
		}
		// min keeps a row stored before the cap (up to int4's top) writable.
		version = min(max(c.Version, ex.Version+1), math.MaxInt32)
	}
	var deleted *time.Time
	if c.DeletedAt != nil {
		deleted = &c.DeletedAt.Time
	}
	cols, vals, set := "", "", ""
	args := []any{s.id, c.ID, c.Title, c.Snippet, c.ContentMD, c.IsPinned, c.IsTrashed, c.UpdatedAt.Time, deleted, version}
	if s.workspace {
		cols, vals, set = ", updated_by", ", $11", ", updated_by = EXCLUDED.updated_by"
		args = append(args, s.userID)
	}
	n, err := scanNote(tx.QueryRow(ctx, `INSERT INTO `+s.notes+` (`+s.key+`, id, title, snippet, content_md, is_pinned, is_trashed, updated_at, deleted_at, version`+cols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10`+vals+`)
		ON CONFLICT (`+s.key+`, id) DO UPDATE SET
			title = EXCLUDED.title, snippet = EXCLUDED.snippet, content_md = EXCLUDED.content_md,
			is_pinned = EXCLUDED.is_pinned, is_trashed = EXCLUDED.is_trashed, updated_at = EXCLUDED.updated_at,
			deleted_at = EXCLUDED.deleted_at, version = EXCLUDED.version, seq = nextval('notes_seq')`+set+`
		RETURNING `+noteCols, args...))
	if err != nil {
		return res, err
	}
	u.Bytes += addBytes
	u.Notes += addNotes
	res.Status, res.Note = Applied, &n
	return res, nil
}

// saveHistory keeps a replaced version, and only the newest historyKeep per
// note.
func saveHistory(ctx context.Context, tx pgx.Tx, s Scope, n Note, reason string) error {
	_, err := tx.Exec(ctx, `INSERT INTO `+s.history+` (`+s.key+`, note_id, title, content_md, version, updated_at, reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, s.id, n.ID, n.Title, n.ContentMD, n.Version, n.UpdatedAt.Time, reason)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM `+s.history+` WHERE `+s.key+` = $1 AND note_id = $2 AND id NOT IN (
		SELECT id FROM `+s.history+` WHERE `+s.key+` = $1 AND note_id = $2 ORDER BY saved_at DESC, id LIMIT $3)`,
		s.id, n.ID, historyKeep)
	return err
}

// History returns the saved versions of one of the scope's notes, newest first.
// Viewers get none: old versions could hold blocks or drafts their lens
// doesn't show.
// sizeText is n bytes for people, e.g. "1 MB".
func sizeText(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%d KB", (n+1023)>>10)
}

func (st *Store) History(ctx context.Context, s Scope, noteID string) ([]HistoryEntry, error) {
	items := []HistoryEntry{}
	err := pgx.BeginTxFunc(ctx, st.db, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		role, _, _, err := s.access(ctx, tx, false)
		if err != nil || role == RoleViewer {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id::text, note_id, title, content_md, version, updated_at, saved_at, reason
			FROM `+s.history+` WHERE `+s.key+` = $1 AND note_id = $2 ORDER BY saved_at DESC, id`, s.id, noteID)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (HistoryEntry, error) {
			var h HistoryEntry
			err := r.Scan(&h.ID, &h.NoteID, &h.Title, &h.ContentMD, &h.Version, &h.UpdatedAt.Time, &h.SavedAt.Time, &h.Reason)
			return h, err
		})
		return err
	})
	return items, err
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

// NewStore returns a Store for other packages (the AI review queue) that
// write notes through the same rules as sync.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{db: pool, maxBytes: MaxTotalBytes, maxNotes: MaxNotes, pageSize: pullPageNotes}
}
