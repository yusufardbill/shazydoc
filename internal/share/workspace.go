package share

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/core"
	"github.com/yusufardbill/shazydoc/internal/identity"
)

// Workspace notes: a member may share when the workspace's setting allows
// their role (owner always, editors when share_role is 'editor', viewers
// never) and the workspace's plan includes sharing. A link keeps working only
// while that stays true for the member who made it. Leaving, being removed or
// losing the role stops the member's links for good (the workspace package
// revokes them); the checks here make sure a link never outlives its maker's
// rights even so.
//
// Only a verified note that isn't limited to some roles is public: what the
// workspace hides from its own viewers must not be on the internet. When a
// note stops qualifying (an editor's change sends it back to review), its
// link pauses until the owner verifies it again.

// pausedBy says why a note's content may not be public, "" when it may.
func pausedBy(content string) string {
	m := core.ParseMeta(content)
	switch {
	case !core.Visible(m, core.Policy{VerifiedOnly: true}):
		return "the note isn't verified"
	case !core.Visible(m, core.Policy{StrictRoles: true}):
		return "the note is limited to some roles"
	}
	return ""
}

// makerMayShare is true when the link l's maker may share in its workspace w.
const makerMayShare = `EXISTS (SELECT 1 FROM workspace_members m WHERE m.workspace_id = l.workspace_id
	AND m.user_id = l.user_id AND (m.role = 'owner' OR (m.role = 'editor' AND w.share_role = 'editor')))`

const wsLinkCols = `l.slug, l.note_id, l.workspace_id::text, coalesce(n.title, ''), l.noindex, l.created_at,
	coalesce(n.deleted_at IS NULL AND NOT n.is_trashed, false) AND ` + makerMayShare + `,
	u.email, w.plan, l.user_id::text, coalesce(n.content_md, '')`

const wsLinkFrom = ` FROM share_links l
	JOIN workspaces w ON w.id = l.workspace_id
	JOIN users u ON u.id = l.user_id
	LEFT JOIN workspace_notes n ON n.workspace_id = l.workspace_id AND n.id = l.note_id`

func (h *Handler) scanWSLink(row pgx.Row, caller string, owner bool) (Link, error) {
	var l Link
	var plan, maker, content string
	err := row.Scan(&l.Slug, &l.NoteID, &l.WorkspaceID, &l.Title, &l.NoIndex, &l.CreatedAt, &l.Live, &l.CreatedBy, &plan, &maker, &content)
	l.URL = h.url(l.Slug)
	if l.Live = l.Live && billing.FeaturesOf(plan).Share; l.Live {
		l.Paused = pausedBy(content)
		l.Live = l.Paused == ""
	}
	l.CanManage = owner || maker == caller
	return l, err
}

// wsMember is the caller's standing in a workspace.
type wsMember struct {
	role, plan, shareRole string
}

func (m wsMember) mayShare() bool {
	return m.role == "owner" || (m.role == "editor" && m.shareRole == "editor")
}

func (m wsMember) planShares() bool { return billing.FeaturesOf(m.plan).Share }

// loadMember reads the caller's membership. In a transaction it share-locks
// the workspace and membership rows, so the setting and the caller's role
// can't change until it commits.
func loadMember(ctx context.Context, q pgx.Tx, wsID, userID string) (wsMember, error) {
	var m wsMember
	err := q.QueryRow(ctx, `SELECT m.role, w.plan, w.share_role FROM workspaces w
		JOIN workspace_members m ON m.workspace_id = w.id AND m.user_id = $2
		WHERE w.id = $1 FOR SHARE OF w, m`, wsID, userID).Scan(&m.role, &m.plan, &m.shareRole)
	return m, err
}

// listWorkspace answers GET /api/shares?workspace_id=: every active link of
// the workspace for its owner, the caller's own links for anyone else.
func (h *Handler) listWorkspace(w http.ResponseWriter, r *http.Request, id identity.Identity, wsID string) {
	if !uuidRe.MatchString(wsID) {
		jsonError(w, http.StatusNotFound, "not found")
		return
	}
	var links []Link
	var m wsMember
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		var err error
		if m, err = loadMember(r.Context(), tx, wsID, id.UserID); err != nil {
			return err
		}
		owner := m.role == "owner"
		q := `SELECT ` + wsLinkCols + wsLinkFrom + ` WHERE l.workspace_id = $1 AND l.revoked_at IS NULL`
		args := []any{wsID}
		if !owner {
			q += ` AND l.user_id = $2`
			args = append(args, id.UserID)
		}
		rows, err := tx.Query(r.Context(), q+` ORDER BY l.created_at DESC`, args...)
		if err != nil {
			return err
		}
		links, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Link, error) { return h.scanWSLink(row, id.UserID, owner) })
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		jsonError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		h.fail(w, "list workspace shares", err)
		return
	}
	if links == nil {
		links = []Link{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links, "can_share": m.mayShare() && m.planShares(), "max_links": MaxLinks})
}

var (
	errNoShareRole = errors.New("role may not share")
	errNoSharePlan = errors.New("plan doesn't share")
	errNotPublic   = errors.New("note may not be public")
)

// createWorkspace makes (or returns) the one active link for a workspace note.
func (h *Handler) createWorkspace(w http.ResponseWriter, r *http.Request, id identity.Identity, wsID, noteID string, noindex bool) {
	if !uuidRe.MatchString(wsID) {
		jsonError(w, http.StatusNotFound, "not found")
		return
	}
	var link Link
	var m wsMember
	var paused string
	created := false
	err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		created = false
		var err error
		if m, err = loadMember(r.Context(), tx, wsID, id.UserID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errNotMember
			}
			return err
		}
		if !m.mayShare() {
			return errNoShareRole
		}
		if !m.planShares() {
			return errNoSharePlan
		}
		// Serialize per workspace so the limit and one-link-per-note hold.
		if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended('share:ws:' || $1, 0))`, wsID); err != nil {
			return err
		}
		var live bool
		var content string
		err = tx.QueryRow(r.Context(), `SELECT deleted_at IS NULL AND NOT is_trashed, content_md FROM workspace_notes WHERE workspace_id = $1 AND id = $2`,
			wsID, noteID).Scan(&live, &content)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !live) {
			return pgx.ErrNoRows
		}
		if err != nil {
			return err
		}
		owner := m.role == "owner"
		q := `SELECT ` + wsLinkCols + wsLinkFrom + ` WHERE l.workspace_id = $1 AND l.note_id = $2 AND l.revoked_at IS NULL`
		link, err = h.scanWSLink(tx.QueryRow(r.Context(), q, wsID, noteID), id.UserID, owner)
		if err == nil {
			return nil // already shared: same link
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if paused = pausedBy(content); paused != "" {
			return errNotPublic
		}
		var n int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM share_links WHERE workspace_id = $1 AND revoked_at IS NULL`, wsID).Scan(&n); err != nil {
			return err
		}
		if n >= MaxLinks {
			return errLimit
		}
		slug := newSlug()
		if _, err := tx.Exec(r.Context(), `INSERT INTO share_links (slug, user_id, note_id, noindex, workspace_id) VALUES ($1, $2, $3, $4, $5)`,
			slug, id.UserID, noteID, noindex, wsID); err != nil {
			return err
		}
		if err := audit.Log(r.Context(), tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.ShareCreate,
			Detail: map[string]any{"note_id": noteID, "noindex": noindex}}); err != nil {
			return err
		}
		created = true
		link, err = h.scanWSLink(tx.QueryRow(r.Context(), q, wsID, noteID), id.UserID, owner)
		return err
	})
	switch {
	case errors.Is(err, errNotMember):
		jsonError(w, http.StatusNotFound, "not found")
	case errors.Is(err, errNoShareRole):
		msg := "Only the workspace owner can share links here."
		if m.shareRole == "editor" {
			msg = "Only the owner and editors can share links here."
		}
		jsonError(w, http.StatusForbidden, msg)
	case errors.Is(err, errNoSharePlan):
		jsonError(w, http.StatusForbidden, "This workspace's plan doesn't include share links.")
	case errors.Is(err, errNotPublic):
		jsonError(w, http.StatusConflict, "This note can't be shared: "+paused+". Only verified notes for every role can be public.")
	case errors.Is(err, pgx.ErrNoRows):
		jsonError(w, http.StatusNotFound, "Sync this note first, then share it.")
	case errors.Is(err, errLimit):
		jsonError(w, http.StatusConflict, "This workspace can have up to "+strconv.Itoa(MaxLinks)+" share links. Stop sharing one first.")
	case err != nil:
		h.fail(w, "create workspace share", err)
	default:
		status := http.StatusOK
		if created {
			status = http.StatusCreated
		}
		writeJSON(w, status, link)
	}
}

var errNotMember = errors.New("not a member")

// lookupWorkspace finds a workspace link that may be shown now.
func (h *Handler) lookupWorkspace(ctx context.Context, p public, slug string) (public, bool, error) {
	var plan, content string
	err := h.db.QueryRow(ctx, `SELECT w.plan, n.content_md, n.updated_at
		FROM share_links l
		JOIN workspaces w ON w.id = l.workspace_id
		JOIN workspace_notes n ON n.workspace_id = l.workspace_id AND n.id = l.note_id
		WHERE l.slug = $1 AND l.revoked_at IS NULL AND n.deleted_at IS NULL AND NOT n.is_trashed
		  AND `+makerMayShare, slug).Scan(&plan, &content, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, nil
	}
	if err != nil || !billing.FeaturesOf(plan).Share {
		return p, false, err
	}
	if pausedBy(content) != "" {
		return p, false, nil
	}
	p.show(content)
	p.ReportURL = h.cfg.ReportURL
	return p, true, nil
}
