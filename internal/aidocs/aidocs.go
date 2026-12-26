// Package aidocs is the Phase 2 AI layer over workspace notes (docs/planning/phase-2.md):
// scoped role tokens, lens-filtered documents, the AI Context Pack, the
// review queue for propose_update and flag_mismatch, and the Read-Only Feed.
//
// Two rules hold everywhere. The filter comes from the token (its
// workspace, lens and scope), never from arguments an AI sends. And an AI
// never writes a note: it can only leave a proposal that an owner or editor
// accepts, and nothing it proposes may verify a note or turn on ai_safe.
package aidocs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/core"
	"github.com/yusufardbill/shazydoc/internal/notesync"
	"github.com/yusufardbill/shazydoc/internal/ratelimit"
)

// Token scopes.
const (
	ScopeFeedback  = "feedback"  // Read & Feedback MCP and the Read-Only Feed
	ScopeDeveloper = "developer" // Developer Two-Way MCP and the CLI
)

// Limits.
const (
	MaxMessageRunes  = 2000
	MaxOpenProposals = 200 // per workspace
	proposalsPerHour = 20  // per token
	flagsPerHour     = 30  // per token
	tokenPrefix      = "shz_mcp_"
)

// Errors with messages meant for the AI client or the reviewer.
var (
	ErrNotFound    = errors.New("No document with that id.")
	ErrForbidden   = errors.New("This token can't do that.")
	ErrPlanEnded   = errors.New("This workspace's plan has ended, so AI access is paused.")
	ErrHumanOnly   = errors.New("AI agents can't mark a note verified, turn on ai_safe or change last_verified. A person does that in Shazydoc.")
	ErrNoChange    = errors.New("The proposal doesn't change the note.")
	ErrQueueFull   = errors.New("The review queue is full. Ask a person to review open proposals first.")
	ErrRateLimited = errors.New("This token has sent too many proposals or reports this hour. Try later.")
	ErrTooLarge    = errors.New("The proposed note is too large.")
	ErrBadText     = errors.New("The text isn't valid UTF-8 or holds NUL characters.")
	ErrNoMessage   = errors.New("Say what is wrong (up to 2000 characters).")
	ErrFindings    = errors.New("This proposal has possible secrets or hidden characters. Review them and confirm to accept.")
	ErrDecided     = errors.New("This proposal was already handled.")
	ErrOutdated    = errors.New("The note changed since this proposal was made, so it was marked stale.")
)

// StaleError says the note moved on since the version an AI read.
type StaleError struct{ Current int }

func (e StaleError) Error() string {
	return fmt.Sprintf("The note is at version %d now. Read it again with get_doc and redo the change on that version.", e.Current)
}

// Caller is who a scoped token acts for. Lens and workspace come from the
// token and the membership, never from the request.
type Caller struct {
	TokenID, UserID, WorkspaceID, Lens, Scope, Role string
	approved                                        []string
}

// Policy is the filter a caller's documents pass. Feedback tokens see only
// verified, AI-safe documents; developer tokens see every status (agents
// work on drafts too). Both see only their lens.
func (c Caller) Policy() core.Policy {
	p := core.Policy{Lens: c.Lens, StrictRoles: true}
	if c.Scope == ScopeFeedback {
		p.VerifiedOnly, p.AISafeOnly = true, true
	}
	return p
}

// HashToken is how tokens are stored (sha256, as in the mcp package).
func HashToken(tok string) []byte {
	sum := sha256.Sum256([]byte(tok))
	return sum[:]
}

func wellFormed(tok string) bool {
	if !strings.HasPrefix(tok, tokenPrefix) || len(tok) != len(tokenPrefix)+43 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(tok[len(tokenPrefix):])
	return err == nil
}

// Store holds the SQL.
type Store struct {
	db     *pgxpool.Pool
	notes  *notesync.Store
	propRL *ratelimit.Limiter
	flagRL *ratelimit.Limiter
	now    func() time.Time
	// onQueue, when set, is told (in its own goroutine) that a workspace's
	// review queue changed: a proposal or report came in or was decided.
	onQueue func(wsID string)
}

// OnQueueChange sets the hook that hears about review queue changes.
func (s *Store) OnQueueChange(fn func(wsID string)) { s.onQueue = fn }

func (s *Store) queueChanged(wsID string) {
	if s.onQueue != nil {
		go s.onQueue(wsID)
	}
}

// NewStore returns the store.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{db: pool, notes: notesync.NewStore(pool),
		propRL: ratelimit.New(proposalsPerHour, time.Hour), flagRL: ratelimit.New(flagsPerHour, time.Hour), now: time.Now}
}

// Lookup returns the live scoped token's caller. Membership, the member's
// current lens and the workspace plan are checked on every call, so a
// removed member or a changed lens stops a token at once.
func (s *Store) Lookup(ctx context.Context, tok, scope string) (Caller, bool, error) {
	var c Caller
	if !wellFormed(tok) {
		return c, false, nil
	}
	var plan string
	err := s.db.QueryRow(ctx, `SELECT t.id::text, t.user_id::text, t.workspace_id::text, t.lens, t.scope, m.role, w.plan, t.approved_findings
		FROM mcp_tokens t
		JOIN workspace_members m ON m.workspace_id = t.workspace_id AND m.user_id = t.user_id AND m.lens = t.lens
		JOIN workspaces w ON w.id = t.workspace_id
		WHERE t.token_hash = $1 AND t.scope = $2 AND t.revoked_at IS NULL AND t.expires_at > $3`,
		HashToken(tok), scope, s.now()).Scan(&c.TokenID, &c.UserID, &c.WorkspaceID, &c.Lens, &c.Scope, &c.Role, &plan, &c.approved)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if scope == ScopeDeveloper && c.Role == notesync.RoleViewer {
		return c, false, nil
	}
	if plan == "free" {
		return c, false, ErrPlanEnded
	}
	now := s.now()
	_, err = s.db.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = $2
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $3)`, c.TokenID, now, now.Add(-time.Minute))
	return c, true, err
}

// Doc is a workspace document as a caller sees it.
type Doc struct {
	ID        string
	Title     string
	Version   int
	UpdatedAt time.Time
	Meta      core.Meta
	Content   string // lens-filtered (FilterLens), or a lens view with placeholders
	Stale     string // why it needs re-verification, or ""
}

type rawNote struct {
	id, content string
	version     int
	updated     time.Time
	pinned      bool
	trashed     bool
}

func (s *Store) rawNotes(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, wsID, id string) ([]rawNote, error) {
	sql := `SELECT id, content_md, version, updated_at, is_pinned, is_trashed FROM workspace_notes
		WHERE workspace_id = $1 AND deleted_at IS NULL AND NOT is_trashed`
	args := []any{wsID}
	if id != "" {
		sql += ` AND id = $2`
		args = append(args, id)
	}
	rows, err := q.Query(ctx, sql+` ORDER BY updated_at DESC, id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (rawNote, error) {
		var n rawNote
		err := r.Scan(&n.id, &n.content, &n.version, &n.updated, &n.pinned, &n.trashed)
		return n, err
	})
}

func (s *Store) toDoc(n rawNote, lens string, view bool) Doc {
	m := core.ParseMeta(n.content)
	content := core.FilterLens(n.content, lens)
	title, _ := core.DeriveMeta(content)
	if view {
		content = core.LensView(n.content, lens)
	}
	_, why := core.Stale(m, n.updated, s.now())
	return Doc{ID: n.id, Title: title, Version: n.version, UpdatedAt: n.updated.UTC(), Meta: m, Content: content, Stale: why}
}

// Docs lists the documents a caller may read, newest first.
func (s *Store) Docs(ctx context.Context, c Caller) ([]Doc, error) {
	return s.DocsFor(ctx, c.WorkspaceID, c.Policy())
}

// DocViews is Docs with every document as Doc(view) returns it: developers
// get the editable lens view.
func (s *Store) DocViews(ctx context.Context, c Caller) ([]Doc, error) {
	return s.docs(ctx, c.WorkspaceID, c.Policy(), c.Scope == ScopeDeveloper)
}

// DocsFor lists a workspace's documents that pass a policy.
func (s *Store) DocsFor(ctx context.Context, wsID string, p core.Policy) ([]Doc, error) {
	return s.docs(ctx, wsID, p, false)
}

func (s *Store) docs(ctx context.Context, wsID string, p core.Policy, view bool) ([]Doc, error) {
	notes, err := s.rawNotes(ctx, s.db, wsID, "")
	if err != nil {
		return nil, err
	}
	out := []Doc{}
	for _, n := range notes {
		if core.Visible(core.ParseMeta(n.content), p) {
			out = append(out, s.toDoc(n, p.Lens, view))
		}
	}
	return out, nil
}

// Doc returns one document. view gives developers the editable lens view,
// where other roles' blocks are placeholders to keep as they are.
func (s *Store) Doc(ctx context.Context, c Caller, id string, view bool) (Doc, error) {
	notes, err := s.rawNotes(ctx, s.db, c.WorkspaceID, id)
	if err != nil {
		return Doc{}, err
	}
	if len(notes) == 0 || !core.Visible(core.ParseMeta(notes[0].content), c.Policy()) {
		return Doc{}, ErrNotFound
	}
	return s.toDoc(notes[0], c.Lens, view && c.Scope == ScopeDeveloper), nil
}

// ---------- proposals ----------

// Finding is a scanner hit or a hidden character in a proposal, with the
// value masked.
type Finding struct {
	Rule    string `json:"rule"`
	Label   string `json:"label"`
	Line    int    `json:"line"`
	Excerpt string `json:"excerpt"`
}

// NewFindings lists what the proposal adds: secrets and hidden characters
// that aren't already in the current note.
func NewFindings(before, after string) []Finding {
	seen := map[string]bool{}
	for _, f := range core.Scan(before) {
		seen[f.Fingerprint] = true
	}
	out := []Finding{}
	for _, f := range core.Scan(after) {
		if !seen[f.Fingerprint] {
			out = append(out, Finding{Rule: f.Rule, Label: f.Label, Line: f.Line, Excerpt: f.Excerpt})
		}
	}
	if len(core.HiddenChars(after)) > len(core.HiddenChars(before)) {
		for _, h := range core.HiddenChars(after) {
			out = append(out, Finding{Rule: "hidden_char", Label: "Hidden character", Line: h.Line, Excerpt: h.Code})
		}
	}
	return out
}

// humanOnly is the Human-Only Verify lock for AI proposals.
func humanOnly(before, after string) bool {
	b, a := core.ParseMeta(before), core.ParseMeta(after)
	return (a.Status == core.StatusVerified && b.Status != core.StatusVerified) ||
		(a.AISafe && !b.AISafe) || (a.LastVerified != b.LastVerified)
}

func validText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func cleanMessage(m string) (string, bool) {
	m = strings.TrimSpace(m)
	return m, validText(m) && utf8.RuneCountInString(m) <= MaxMessageRunes
}

// Propose stores a propose_update draft. edited is the document as the
// developer token read it (lens view with placeholders), changed; base is
// the version it was read at. Returns the proposal id and its findings.
func (s *Store) Propose(ctx context.Context, c Caller, noteID string, base int, edited, message string) (string, []Finding, error) {
	if c.Scope != ScopeDeveloper {
		return "", nil, ErrForbidden
	}
	msg, ok := cleanMessage(message)
	if !ok {
		return "", nil, ErrNoMessage
	}
	if !validText(edited) {
		return "", nil, ErrBadText
	}
	if len(edited) > notesync.MaxNoteBytes {
		return "", nil, ErrTooLarge
	}
	var id string
	var findings []Finding
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		notes, err := s.rawNotes(ctx, tx, c.WorkspaceID, noteID)
		if err != nil {
			return err
		}
		if len(notes) == 0 || !core.Visible(core.ParseMeta(notes[0].content), c.Policy()) {
			return ErrNotFound
		}
		cur := notes[0]
		if base != cur.version {
			return StaleError{Current: cur.version}
		}
		merged, err := core.MergeLensView(cur.content, edited, c.Lens)
		if err != nil {
			return err
		}
		if len(merged) > notesync.MaxNoteBytes {
			return ErrTooLarge
		}
		if merged == cur.content {
			return ErrNoChange
		}
		if humanOnly(cur.content, merged) {
			return ErrHumanOnly
		}
		if err := s.queueRoom(ctx, tx, c.WorkspaceID); err != nil {
			return err
		}
		if !s.propRL.Allow(c.TokenID) {
			return ErrRateLimited
		}
		findings = NewFindings(cur.content, merged)
		fj, _ := json.Marshal(findings)
		if err := tx.QueryRow(ctx, `INSERT INTO ai_proposals (workspace_id, note_id, kind, base_version, base_content_md, content_md,
				message, author_type, author_id, token_id, lens, findings)
			VALUES ($1, $2, 'update', $3, $4, $5, $6, 'ai-agent', $7, $8, $9, $10) RETURNING id::text`,
			c.WorkspaceID, noteID, base, cur.content, merged, msg, c.UserID, c.TokenID, c.Lens, fj).Scan(&id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: c.WorkspaceID, ActorID: c.UserID, Action: audit.AIProposalCreate,
			Detail: map[string]any{"proposal_id": id, "note_id": noteID, "kind": "update", "token_id": c.TokenID, "findings": len(findings)}})
	})
	if err == nil {
		s.queueChanged(c.WorkspaceID)
	}
	return id, findings, err
}

// ProposeNew stores a suggestion for a new note, which gets the id noteID if
// a reviewer accepts it. Returns the proposal id and its findings.
func (s *Store) ProposeNew(ctx context.Context, c Caller, noteID, content, message string) (string, []Finding, error) {
	if c.Scope != ScopeDeveloper {
		return "", nil, ErrForbidden
	}
	msg, ok := cleanMessage(message)
	if !ok {
		return "", nil, ErrNoMessage
	}
	if !validText(content) {
		return "", nil, ErrBadText
	}
	if len(content) > notesync.MaxNoteBytes {
		return "", nil, ErrTooLarge
	}
	if humanOnly("", content) {
		return "", nil, ErrHumanOnly
	}
	findings := NewFindings("", content)
	fj, _ := json.Marshal(findings)
	var id string
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := s.queueRoom(ctx, tx, c.WorkspaceID); err != nil {
			return err
		}
		if !s.propRL.Allow(c.TokenID) {
			return ErrRateLimited
		}
		if err := tx.QueryRow(ctx, `INSERT INTO ai_proposals (workspace_id, note_id, kind, base_version, content_md,
				message, author_type, author_id, token_id, lens, findings)
			VALUES ($1, $2, 'create', 0, $3, $4, 'ai-agent', $5, $6, $7, $8) RETURNING id::text`,
			c.WorkspaceID, noteID, content, msg, c.UserID, c.TokenID, c.Lens, fj).Scan(&id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: c.WorkspaceID, ActorID: c.UserID, Action: audit.AIProposalCreate,
			Detail: map[string]any{"proposal_id": id, "note_id": noteID, "kind": "create", "token_id": c.TokenID, "findings": len(findings)}})
	})
	if err == nil {
		s.queueChanged(c.WorkspaceID)
	}
	return id, findings, err
}

// Flag stores a flag_mismatch report: the AI says a document doesn't match
// reality (code, API, behaviour).
func (s *Store) Flag(ctx context.Context, c Caller, noteID, message string) (string, error) {
	msg, ok := cleanMessage(message)
	if !ok || msg == "" {
		return "", ErrNoMessage
	}
	var id string
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		notes, err := s.rawNotes(ctx, tx, c.WorkspaceID, noteID)
		if err != nil {
			return err
		}
		if len(notes) == 0 || !core.Visible(core.ParseMeta(notes[0].content), c.Policy()) {
			return ErrNotFound
		}
		if err := s.queueRoom(ctx, tx, c.WorkspaceID); err != nil {
			return err
		}
		if !s.flagRL.Allow(c.TokenID) {
			return ErrRateLimited
		}
		if err := tx.QueryRow(ctx, `INSERT INTO ai_proposals (workspace_id, note_id, kind, base_version, message,
				author_type, author_id, token_id, lens)
			VALUES ($1, $2, 'mismatch', $3, $4, 'ai-agent', $5, $6, $7) RETURNING id::text`,
			c.WorkspaceID, noteID, notes[0].version, msg, c.UserID, c.TokenID, c.Lens).Scan(&id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: c.WorkspaceID, ActorID: c.UserID, Action: audit.AIProposalCreate,
			Detail: map[string]any{"proposal_id": id, "note_id": noteID, "kind": "mismatch", "token_id": c.TokenID}})
	})
	if err == nil {
		s.queueChanged(c.WorkspaceID)
	}
	return id, err
}

func (s *Store) queueRoom(ctx context.Context, tx pgx.Tx, wsID string) error {
	// One writer at a time per workspace queue, so the cap holds.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('ai_proposals:' || $1, 0))`, wsID); err != nil {
		return err
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM ai_proposals WHERE workspace_id = $1 AND status = 'open'`, wsID).Scan(&open); err != nil {
		return err
	}
	if open >= MaxOpenProposals {
		return ErrQueueFull
	}
	return nil
}

// Proposal is a review queue item.
type Proposal struct {
	ID          string     `json:"id"`
	NoteID      string     `json:"note_id"`
	NoteTitle   string     `json:"note_title"`
	Kind        string     `json:"kind"`
	BaseVersion int        `json:"base_version"`
	NoteVersion int        `json:"note_version"` // current; differs from base when stale
	BaseContent string     `json:"base_content_md"`
	Content     string     `json:"content_md"`
	Message     string     `json:"message"`
	AuthorType  string     `json:"author_type"`
	Author      string     `json:"author"`
	Lens        string     `json:"lens"`
	Findings    []Finding  `json:"findings"`
	Status      string     `json:"status"`
	DecidedBy   string     `json:"decided_by"`
	DecidedAt   *time.Time `json:"decided_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

// reviewer checks the caller is an owner or editor of the workspace.
func reviewer(ctx context.Context, q pgx.Tx, wsID, userID string) (string, error) {
	var role string
	err := q.QueryRow(ctx, `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2 FOR SHARE`, wsID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err == nil && role == notesync.RoleViewer {
		return role, ErrForbidden
	}
	return role, err
}

// Queue lists a workspace's proposals for owners and editors: open ones, or
// the latest 50 handled ones with status "done".
func (s *Store) Queue(ctx context.Context, wsID, userID, status string) ([]Proposal, error) {
	out := []Proposal{}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := reviewer(ctx, tx, wsID, userID); err != nil {
			return err
		}
		where := `p.status = 'open' ORDER BY p.created_at`
		if status == "done" {
			where = `p.status <> 'open' ORDER BY p.decided_at DESC NULLS LAST LIMIT 50`
		}
		rows, err := tx.Query(ctx, `SELECT p.id::text, p.note_id, coalesce(n.title, ''), p.kind, p.base_version, coalesce(n.version, 0),
				p.base_content_md, p.content_md, p.message, p.author_type, coalesce(u.email, ''), p.lens, p.findings, p.status,
				coalesce(d.email, ''), p.decided_at, p.created_at
			FROM ai_proposals p
			LEFT JOIN workspace_notes n ON n.workspace_id = p.workspace_id AND n.id = p.note_id AND n.deleted_at IS NULL
			LEFT JOIN users u ON u.id = p.author_id
			LEFT JOIN users d ON d.id = p.decided_by
			WHERE p.workspace_id = $1 AND `+where, wsID)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Proposal, error) {
			var p Proposal
			var fj []byte
			err := r.Scan(&p.ID, &p.NoteID, &p.NoteTitle, &p.Kind, &p.BaseVersion, &p.NoteVersion, &p.BaseContent, &p.Content,
				&p.Message, &p.AuthorType, &p.Author, &p.Lens, &fj, &p.Status, &p.DecidedBy, &p.DecidedAt, &p.CreatedAt)
			if err == nil {
				err = json.Unmarshal(fj, &p.Findings)
			}
			if p.Kind == "create" && p.NoteTitle == "" {
				p.NoteTitle, _ = core.DeriveMeta(p.Content)
			}
			return p, err
		})
		return err
	})
	return out, err
}

// Decide accepts, rejects or resolves a proposal. Accepting an edit or a
// new note writes it through notesync with the strict base check and the same
// human-only verify lock as any edit, as the reviewer.
func (s *Store) Decide(ctx context.Context, wsID, userID, id, action string, ackFindings bool) error {
	var p struct {
		noteID, kind, content string
		base                  int
		findings              []byte
	}
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := reviewer(ctx, tx, wsID, userID); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT note_id, kind, content_md, base_version, findings FROM ai_proposals
			WHERE id = $1 AND workspace_id = $2 AND status = 'open'`, id, wsID).Scan(&p.noteID, &p.kind, &p.content, &p.base, &p.findings)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDecided
		}
		return err
	})
	if err != nil {
		return err
	}
	status := map[string]string{"reject": "rejected", "resolve": "resolved", "accept": "accepted"}[action]
	switch {
	case status == "":
		return ErrForbidden
	case action == "accept" && p.kind == "mismatch", action == "resolve" && p.kind != "mismatch":
		return ErrForbidden
	}
	if action == "accept" {
		if string(p.findings) != "[]" && !ackFindings {
			return ErrFindings
		}
		var cur rawNote
		err := s.db.QueryRow(ctx, `SELECT is_pinned, is_trashed FROM workspace_notes WHERE workspace_id = $1 AND id = $2`,
			wsID, p.noteID).Scan(&cur.pinned, &cur.trashed)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		title, snippet := core.DeriveMeta(p.content)
		now := s.now().UTC().Truncate(time.Millisecond)
		res, err := s.notes.Push(ctx, notesync.Workspace(wsID, userID), []notesync.Change{{
			Note: notesync.Note{ID: p.noteID, Title: title, Snippet: snippet, ContentMD: p.content, IsPinned: cur.pinned,
				IsTrashed: cur.trashed, UpdatedAt: notesync.Time{Time: now}, Version: p.base + 1},
			BaseVersion: p.base, RequireBase: p.kind == "update", HistoryReason: notesync.HistoryAIEdit,
		}}, now)
		if err != nil {
			return err
		}
		if res[0].Status != notesync.Applied {
			if res[0].Error == notesync.ErrStaleBase.Error() {
				status = "stale"
				if err := s.mark(ctx, wsID, userID, id, status); err != nil {
					return err
				}
				return ErrOutdated
			}
			return errors.New(res[0].Error)
		}
	}
	return s.mark(ctx, wsID, userID, id, status)
}

func (s *Store) mark(ctx context.Context, wsID, userID, id, status string) error {
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE ai_proposals SET status = $3, decided_by = $4, decided_at = now()
			WHERE id = $1 AND workspace_id = $2 AND status = 'open'`, id, wsID, status, userID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrDecided
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: userID, Action: audit.AIProposalDecide,
			Detail: map[string]any{"proposal_id": id, "status": status}})
	})
	if err == nil {
		s.queueChanged(wsID)
	}
	return err
}

// nonce makes pack delimiters unguessable, so document text can't close them.
func nonce() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
