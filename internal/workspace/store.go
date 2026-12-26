package workspace

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yusufardbill/shazydoc/internal/audit"
	"github.com/yusufardbill/shazydoc/internal/billing"
	"github.com/yusufardbill/shazydoc/internal/identity"
)

// Store holds the SQL. Every query that touches a workspace first loads the
// caller's membership for (workspace_id, user_id) in the same transaction.
type Store struct {
	db *pgxpool.Pool
}

// Workspace is one workspace as the caller sees it.
type Workspace struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	Plan    string `json:"plan"`
	Members int    `json:"members"`
	// Lens is the caller's role lens (Phase 2), "" for none. Viewers sync a
	// lens-filtered copy; owners and editors sync the full notes.
	Lens string `json:"lens"`
	// MemberLimit and CanInvite follow from Plan (MemberLimit).
	MemberLimit int  `json:"member_limit"`
	CanInvite   bool `json:"can_invite"`
	// ReadOnly: the owner's team plan ended (plan "free"), so nobody can
	// change notes until it is renewed. Reading and export still work.
	ReadOnly bool `json:"read_only"`
	// ShareRole is who may make public share links: "owner" (the owner
	// only) or "editor" (the owner and editors). CanShare is whether the
	// caller may, now: allowed role and a plan that includes sharing.
	ShareRole string `json:"share_role"`
	CanShare  bool   `json:"can_share"`
	// ReviewOpen counts open AI proposals and reports in the review queue,
	// for owners and editors (always 0 for viewers).
	ReviewOpen int `json:"review_open"`
}

// Invite is a pending invite. Email is set for the owner's view; Workspace
// and InvitedBy for the invitee's.
type Invite struct {
	ID        string    `json:"id"`
	Email     string    `json:"email,omitempty"`
	Role      string    `json:"role"`
	Workspace string    `json:"workspace_name,omitempty"`
	InvitedBy string    `json:"invited_by,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// List is what GET /api/workspaces returns.
type List struct {
	Workspaces []Workspace `json:"workspaces"`
	Invites    []Invite    `json:"invites"`
	CanCreate  bool        `json:"can_create"`
	// PersonalReview is the account's own AI review queue (Propose only
	// tokens): shown in the personal space once there is such a token or
	// anything was ever proposed.
	PersonalReview PersonalReview `json:"personal_review"`
	Owned          int            `json:"-"`
}

// PersonalReview counts the open items in the account's own AI review queue.
type PersonalReview struct {
	Open int  `json:"open"`
	Show bool `json:"show"`
}

// Member is one row of the members list.
type Member struct {
	UserID string    `json:"user_id"`
	Email  string    `json:"email"`
	Name   string    `json:"name"`
	Role   string    `json:"role"`
	Lens   string    `json:"lens"`
	Since  time.Time `json:"since"`
}

// Members is what GET /api/workspaces/{ws}/members returns. Invites are only
// filled in for the owner.
type Members struct {
	Workspace Workspace `json:"workspace"`
	Members   []Member  `json:"members"`
	Invites   []Invite  `json:"invites"`
}

// AuditEntry is one row of the audit log as the owner sees it.
type AuditEntry struct {
	At          time.Time      `json:"at"`
	Action      string         `json:"action"`
	Actor       string         `json:"actor"`
	TargetEmail string         `json:"target"`
	Detail      map[string]any `json:"detail"`
}

func withLimits(ws Workspace) Workspace {
	ws.MemberLimit, ws.CanInvite = MemberLimit(ws.Plan)
	ws.ReadOnly = ws.Plan == PlanFree
	ws.CanShare = billing.FeaturesOf(ws.Plan).Share && MayShare(ws.Role, ws.ShareRole)
	return ws
}

// MayShare reports whether a member with role may make share links in a
// workspace whose setting is shareRole. Viewers never may.
func MayShare(role, shareRole string) bool {
	return role == RoleOwner || (role == RoleEditor && shareRole == ShareEditors)
}

// stopLinks ends share links in the workspace made by userID, or by every
// member who isn't the owner when userID is "". It returns how many.
func stopLinks(ctx context.Context, tx pgx.Tx, wsID, userID string) (int64, error) {
	q := `UPDATE share_links l SET revoked_at = now() WHERE l.workspace_id = $1 AND l.revoked_at IS NULL AND l.user_id = $2`
	args := []any{wsID, userID}
	if userID == "" {
		q = `UPDATE share_links l SET revoked_at = now() WHERE l.workspace_id = $1 AND l.revoked_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM workspace_members m WHERE m.workspace_id = l.workspace_id AND m.user_id = l.user_id AND m.role = 'owner')`
		args = args[:1]
	}
	tag, err := tx.Exec(ctx, q, args...)
	return tag.RowsAffected(), err
}

// member loads the caller's membership. lock holds the workspace row so membership changes in one workspace are serialized; otherwise
// the membership row is shared-locked so it can't be removed mid-request.
func member(ctx context.Context, tx pgx.Tx, wsID, userID string, lock bool) (Workspace, error) {
	q := `SELECT w.id::text, w.name, m.role, w.plan, m.lens, w.share_role FROM workspaces w
		JOIN workspace_members m ON m.workspace_id = w.id AND m.user_id = $2
		WHERE w.id = $1`
	if lock {
		// NO KEY UPDATE, so note writes (which key-share the workspace row
		// through their foreign key) don't deadlock with it.
		q += ` FOR NO KEY UPDATE OF w`
	} else {
		q += ` FOR SHARE OF m`
	}
	var ws Workspace
	err := tx.QueryRow(ctx, q, wsID, userID).Scan(&ws.ID, &ws.Name, &ws.Role, &ws.Plan, &ws.Lens, &ws.ShareRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return ws, errNotFound
	}
	return withLimits(ws), err
}

// owner is member plus the owner check, with the workspace row locked.
func owner(ctx context.Context, tx pgx.Tx, wsID, userID string) (Workspace, error) {
	ws, err := member(ctx, tx, wsID, userID, true)
	if err == nil && ws.Role != RoleOwner {
		err = errForbidden
	}
	return ws, err
}

// seats counts active members plus pending invites, which together may not
// pass the plan's limit.
func seats(ctx context.Context, tx pgx.Tx, wsID string, now time.Time) (members, invites int, err error) {
	err = tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM workspace_members WHERE workspace_id = $1),
		(SELECT count(*) FROM workspace_invites WHERE workspace_id = $1 AND expires_at > $2)`, wsID, now).Scan(&members, &invites)
	return
}

func (st *Store) tx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, st.db, fn)
}

// List returns the caller's workspaces and the invites waiting for their
// email address.
func (st *Store) List(ctx context.Context, id identity.Identity, now time.Time) (List, error) {
	out := List{Workspaces: []Workspace{}, Invites: []Invite{}}
	rows, err := st.db.Query(ctx, `SELECT w.id::text, w.name, m.role, w.plan, m.lens, w.share_role,
			(SELECT count(*) FROM workspace_members x WHERE x.workspace_id = w.id),
			CASE WHEN m.role = 'viewer' THEN 0
				ELSE (SELECT count(*) FROM ai_proposals p WHERE p.workspace_id = w.id AND p.status = 'open') END
		FROM workspace_members m JOIN workspaces w ON w.id = m.workspace_id
		WHERE m.user_id = $1 ORDER BY lower(w.name), w.id`, id.UserID)
	if err != nil {
		return out, err
	}
	ws, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Workspace, error) {
		var w Workspace
		err := r.Scan(&w.ID, &w.Name, &w.Role, &w.Plan, &w.Lens, &w.ShareRole, &w.Members, &w.ReviewOpen)
		return withLimits(w), err
	})
	if err != nil {
		return out, err
	}
	for _, w := range ws {
		if w.Role == RoleOwner {
			out.Owned++
		}
	}
	if err := st.db.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM ai_proposals WHERE user_id = $1 AND status = 'open'),
			EXISTS (SELECT 1 FROM mcp_tokens WHERE user_id = $1 AND scope = 'propose' AND revoked_at IS NULL AND expires_at > $2)
				OR EXISTS (SELECT 1 FROM ai_proposals WHERE user_id = $1)`, id.UserID, now).
		Scan(&out.PersonalReview.Open, &out.PersonalReview.Show); err != nil {
		return out, err
	}
	if len(ws) > 0 {
		out.Workspaces = ws
	}
	rows, err = st.db.Query(ctx, `SELECT i.id::text, i.role, w.name, coalesce(u.email, ''), i.expires_at
		FROM workspace_invites i JOIN workspaces w ON w.id = i.workspace_id
		LEFT JOIN users u ON u.id = i.invited_by
		WHERE i.email = $1 AND i.expires_at > $2
		  AND NOT EXISTS (SELECT 1 FROM workspace_members m WHERE m.workspace_id = i.workspace_id AND m.user_id = $3)
		ORDER BY i.created_at`, id.Email, now, id.UserID)
	if err != nil {
		return out, err
	}
	inv, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Invite, error) {
		var i Invite
		err := r.Scan(&i.ID, &i.Role, &i.Workspace, &i.InvitedBy, &i.ExpiresAt)
		return i, err
	})
	if len(inv) > 0 {
		out.Invites = inv
	}
	return out, err
}

// Create makes a workspace with the caller as its owner.
func (st *Store) Create(ctx context.Context, id identity.Identity, name, plan string) (Workspace, error) {
	ws := Workspace{Name: name, Role: RoleOwner, Plan: plan, Members: 1, ShareRole: ShareOwners}
	err := st.tx(ctx, func(tx pgx.Tx) error {
		// Serialize this user's creates so the limit holds.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('workspaces:' || $1, 0))`, id.UserID); err != nil {
			return err
		}
		var owned, joined int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE role = 'owner'), count(*)
			FROM workspace_members WHERE user_id = $1`, id.UserID).Scan(&owned, &joined); err != nil {
			return err
		}
		if owned >= MaxOwned {
			return errTooMany
		}
		if joined >= MaxMemberships {
			return errTooManyJoin
		}
		if err := tx.QueryRow(ctx, `INSERT INTO workspaces (name, owner_id, plan) VALUES ($1, $2, $3) RETURNING id::text`,
			name, id.UserID, plan).Scan(&ws.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`,
			ws.ID, id.UserID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: ws.ID, ActorID: id.UserID, Action: audit.WorkspaceCreate,
			Detail: map[string]any{"plan": plan}})
	})
	return withLimits(ws), err
}

// Rename changes the name (owner only).
func (st *Store) Rename(ctx context.Context, id identity.Identity, wsID, name string) error {
	return st.tx(ctx, func(tx pgx.Tx) error {
		if _, err := owner(ctx, tx, wsID, id.UserID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workspaces SET name = $2 WHERE id = $1`, wsID, name); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.WorkspaceRename})
	})
}

// SetShareRole sets who may make share links (owner only). Going back to
// owners only stops the links that editors made.
func (st *Store) SetShareRole(ctx context.Context, id identity.Identity, wsID, shareRole string) error {
	return st.tx(ctx, func(tx pgx.Tx) error {
		ws, err := owner(ctx, tx, wsID, id.UserID)
		if err != nil || ws.ShareRole == shareRole {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workspaces SET share_role = $2 WHERE id = $1`, wsID, shareRole); err != nil {
			return err
		}
		var stopped int64
		if shareRole == ShareOwners {
			if stopped, err = stopLinks(ctx, tx, wsID, ""); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.WorkspaceShareSetting,
			Detail: map[string]any{"share_role": shareRole, "links_stopped": stopped}})
	})
}

// Delete removes the workspace and all its notes for good (owner only). The
// caller must send the exact name as confirmation.
func (st *Store) Delete(ctx context.Context, id identity.Identity, wsID, confirm string) error {
	return st.tx(ctx, func(tx pgx.Tx) error {
		ws, err := owner(ctx, tx, wsID, id.UserID)
		if err != nil {
			return err
		}
		if confirm != ws.Name {
			return errConfirm
		}
		var notes, members int
		if err := tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM workspace_notes WHERE workspace_id = $1 AND deleted_at IS NULL),
			(SELECT count(*) FROM workspace_members WHERE workspace_id = $1)`, wsID).Scan(&notes, &members); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspaces WHERE id = $1`, wsID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.WorkspaceDelete,
			Detail: map[string]any{"notes": notes, "members": members}})
	})
}

// Members lists the members to any member, and pending invites to the owner.
func (st *Store) Members(ctx context.Context, id identity.Identity, wsID string, now time.Time) (Members, error) {
	out := Members{Members: []Member{}, Invites: []Invite{}}
	err := st.tx(ctx, func(tx pgx.Tx) error {
		ws, err := member(ctx, tx, wsID, id.UserID, false)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT u.id::text, u.email, u.name, m.role, m.lens, m.created_at
			FROM workspace_members m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = $1
			ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'editor' THEN 1 ELSE 2 END, u.email`, wsID)
		if err != nil {
			return err
		}
		out.Members, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
			var m Member
			err := r.Scan(&m.UserID, &m.Email, &m.Name, &m.Role, &m.Lens, &m.Since)
			return m, err
		})
		if err != nil {
			return err
		}
		ws.Members = len(out.Members)
		out.Workspace = ws
		if ws.Role != RoleOwner {
			return nil
		}
		rows, err = tx.Query(ctx, `SELECT id::text, email, role, expires_at FROM workspace_invites
			WHERE workspace_id = $1 AND expires_at > $2 ORDER BY created_at`, wsID, now)
		if err != nil {
			return err
		}
		inv, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Invite, error) {
			var i Invite
			err := r.Scan(&i.ID, &i.Email, &i.Role, &i.ExpiresAt)
			return i, err
		})
		if len(inv) > 0 {
			out.Invites = inv
		}
		return err
	})
	return out, err
}

// Invite creates or refreshes an invite for email (owner only, team plans
// only, within the member limit). It returns the workspace name for the
// invite email.
func (st *Store) Invite(ctx context.Context, id identity.Identity, wsID, email, role string, now time.Time) (Invite, string, error) {
	expires := now.Add(InviteTTL)
	inv := Invite{Email: email, Role: role, ExpiresAt: expires}
	var name string
	err := st.tx(ctx, func(tx pgx.Tx) error {
		ws, err := owner(ctx, tx, wsID, id.UserID)
		if err != nil {
			return err
		}
		name = ws.Name
		if !ws.CanInvite {
			return errPlan
		}
		var isMember bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_members m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND u.email = $2)`, wsID, email).Scan(&isMember); err != nil {
			return err
		}
		if isMember {
			return errExists
		}
		// Re-inviting the same address refreshes its invite; it doesn't take
		// another seat.
		var already bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_invites
			WHERE workspace_id = $1 AND email = $2 AND expires_at > $3)`, wsID, email, now).Scan(&already); err != nil {
			return err
		}
		members, invites, err := seats(ctx, tx, wsID, now)
		if err != nil {
			return err
		}
		if !already && members+invites >= ws.MemberLimit {
			return errFull
		}
		if err := tx.QueryRow(ctx, `INSERT INTO workspace_invites (workspace_id, email, role, invited_by, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (workspace_id, email) DO UPDATE SET role = EXCLUDED.role, invited_by = EXCLUDED.invited_by,
				created_at = EXCLUDED.created_at, expires_at = EXCLUDED.expires_at
			RETURNING id::text`, wsID, email, role, id.UserID, now, expires).Scan(&inv.ID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.MemberInvite,
			TargetEmail: email, Detail: map[string]any{"role": role}})
	})
	return inv, name, err
}

// RevokeInvite withdraws a pending invite (owner only).
func (st *Store) RevokeInvite(ctx context.Context, id identity.Identity, wsID, inviteID string) error {
	return st.tx(ctx, func(tx pgx.Tx) error {
		if _, err := owner(ctx, tx, wsID, id.UserID); err != nil {
			return err
		}
		var email string
		err := tx.QueryRow(ctx, `DELETE FROM workspace_invites WHERE id = $1 AND workspace_id = $2 RETURNING email`,
			inviteID, wsID).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInviteGone
		}
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.InviteRevoke, TargetEmail: email})
	})
}

// Accept joins the workspace from an invite sent to the caller's email.
func (st *Store) Accept(ctx context.Context, id identity.Identity, inviteID string, now time.Time) (Workspace, error) {
	var ws Workspace
	err := st.tx(ctx, func(tx pgx.Tx) error {
		var role string
		err := tx.QueryRow(ctx, `SELECT workspace_id::text, role FROM workspace_invites
			WHERE id = $1 AND email = $2 AND expires_at > $3 FOR UPDATE`, inviteID, id.Email, now).Scan(&ws.ID, &role)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInviteGone
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT name, plan FROM workspaces WHERE id = $1 FOR UPDATE`, ws.ID).Scan(&ws.Name, &ws.Plan); err != nil {
			return err
		}
		ws = withLimits(ws)
		if !ws.CanInvite {
			return errPlan
		}
		var joined int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace_members WHERE user_id = $1`, id.UserID).Scan(&joined); err != nil {
			return err
		}
		if joined >= MaxMemberships {
			return errTooManyJoin
		}
		members, _, err := seats(ctx, tx, ws.ID, now)
		if err != nil {
			return err
		}
		if members >= ws.MemberLimit {
			return errFull
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace_invites WHERE id = $1`, inviteID); err != nil {
			return err
		}
		var existing string
		err = tx.QueryRow(ctx, `SELECT role FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, ws.ID, id.UserID).Scan(&existing)
		if err == nil {
			ws.Role, ws.Members = existing, members // already a member: the invite is just used up
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`,
			ws.ID, id.UserID, role); err != nil {
			return err
		}
		ws.Role, ws.Members = role, members+1
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: ws.ID, ActorID: id.UserID, Action: audit.InviteAccept,
			TargetUserID: id.UserID, TargetEmail: id.Email, Detail: map[string]any{"role": role}})
	})
	return ws, err
}

// Decline deletes an invite sent to the caller's email.
func (st *Store) Decline(ctx context.Context, id identity.Identity, inviteID string) error {
	return st.tx(ctx, func(tx pgx.Tx) error {
		var wsID string
		err := tx.QueryRow(ctx, `DELETE FROM workspace_invites WHERE id = $1 AND email = $2 RETURNING workspace_id::text`,
			inviteID, id.Email).Scan(&wsID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInviteGone
		}
		if err != nil {
			return err
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.InviteDecline, TargetEmail: id.Email})
	})
}

// targetRole loads another member's role in a locked workspace.
func targetRole(ctx context.Context, tx pgx.Tx, wsID, userID string) (role, email string, err error) {
	err = tx.QueryRow(ctx, `SELECT m.role, u.email FROM workspace_members m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND m.user_id = $2`, wsID, userID).Scan(&role, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errNotFound
	}
	return
}

// revokeTokens ends a member's workspace AI tokens, so a token never keeps
// a role or lens the member no longer has.
func revokeTokens(ctx context.Context, tx pgx.Tx, wsID, userID string) error {
	_, err := tx.Exec(ctx, `UPDATE mcp_tokens SET revoked_at = now()
		WHERE workspace_id = $1 AND user_id = $2 AND revoked_at IS NULL`, wsID, userID)
	return err
}

// ChangeMember sets a member's role (editor or viewer) and/or lens (owner
// only). Role changes need a team plan; the owner may also set their own
// lens. Changes apply from the member's next request, and end their
// workspace AI tokens.
func (st *Store) ChangeMember(ctx context.Context, id identity.Identity, wsID, target string, role, lens *string) error {
	return st.tx(ctx, func(tx pgx.Tx) error {
		ws, err := owner(ctx, tx, wsID, id.UserID)
		if err != nil {
			return err
		}
		if role != nil && !ws.CanInvite {
			return errPlan
		}
		var old, oldLens, email string
		err = tx.QueryRow(ctx, `SELECT m.role, m.lens, u.email FROM workspace_members m JOIN users u ON u.id = m.user_id
			WHERE m.workspace_id = $1 AND m.user_id = $2`, wsID, target).Scan(&old, &oldLens, &email)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if role != nil && old == RoleOwner {
			return errOwner
		}
		changed := false
		if role != nil && *role != old {
			if _, err := tx.Exec(ctx, `UPDATE workspace_members SET role = $3 WHERE workspace_id = $1 AND user_id = $2`,
				wsID, target, *role); err != nil {
				return err
			}
			detail := map[string]any{"from": old, "to": *role}
			if !MayShare(*role, ws.ShareRole) {
				n, err := stopLinks(ctx, tx, wsID, target)
				if err != nil {
					return err
				}
				if n > 0 {
					detail["links_stopped"] = n
				}
			}
			if err := audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.MemberRoleChange,
				TargetUserID: target, TargetEmail: email, Detail: detail}); err != nil {
				return err
			}
			changed = true
		}
		if lens != nil && *lens != oldLens {
			if _, err := tx.Exec(ctx, `UPDATE workspace_members SET lens = $3 WHERE workspace_id = $1 AND user_id = $2`,
				wsID, target, *lens); err != nil {
				return err
			}
			if err := audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: audit.MemberLensChange,
				TargetUserID: target, TargetEmail: email, Detail: map[string]any{"from": oldLens, "to": *lens}}); err != nil {
				return err
			}
			changed = true
		}
		if changed {
			return revokeTokens(ctx, tx, wsID, target)
		}
		return nil
	})
}

// Remove takes a member out of the workspace: the owner removing someone,
// or a member leaving. Access ends with the member's next request, because
// every request checks membership in the database; their browser drops its
// copy of the workspace's notes on its next sync.
func (st *Store) Remove(ctx context.Context, id identity.Identity, wsID, target string) error {
	return st.tx(ctx, func(tx pgx.Tx) error {
		ws, err := member(ctx, tx, wsID, id.UserID, true)
		if err != nil {
			return err
		}
		self := target == id.UserID
		if !self && ws.Role != RoleOwner {
			return errForbidden
		}
		role, email, err := targetRole(ctx, tx, wsID, target)
		if err != nil {
			return err
		}
		if role == RoleOwner {
			return errOwner
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, wsID, target); err != nil {
			return err
		}
		if err := revokeTokens(ctx, tx, wsID, target); err != nil {
			return err
		}
		// Their connected apps lose the workspace too, for good.
		if _, err := tx.Exec(ctx, `DELETE FROM mcp_workspace_access a USING mcp_tokens t
			WHERE t.id = a.token_id AND a.workspace_id = $1 AND t.user_id = $2`, wsID, target); err != nil {
			return err
		}
		detail := map[string]any{"role": role}
		n, err := stopLinks(ctx, tx, wsID, target)
		if err != nil {
			return err
		}
		if n > 0 {
			detail["links_stopped"] = n
		}
		action := audit.MemberRemove
		if self {
			action = audit.MemberLeave
		}
		return audit.Log(ctx, tx, audit.Entry{WorkspaceID: wsID, ActorID: id.UserID, Action: action,
			TargetUserID: target, TargetEmail: email, Detail: detail})
	})
}

// Audit returns the newest 100 audit entries for the workspace (owner only).
func (st *Store) Audit(ctx context.Context, id identity.Identity, wsID string) ([]AuditEntry, error) {
	var out []AuditEntry
	err := st.tx(ctx, func(tx pgx.Tx) error {
		ws, err := member(ctx, tx, wsID, id.UserID, false)
		if err != nil {
			return err
		}
		if ws.Role != RoleOwner {
			return errForbidden
		}
		rows, err := tx.Query(ctx, `SELECT a.created_at, a.action, coalesce(u.email, ''), coalesce(a.target_email, ''), a.detail
			FROM audit_log a LEFT JOIN users u ON u.id = a.actor_id
			WHERE a.workspace_id = $1 ORDER BY a.id DESC LIMIT 100`, wsID)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditEntry, error) {
			var e AuditEntry
			err := r.Scan(&e.At, &e.Action, &e.Actor, &e.TargetEmail, &e.Detail)
			return e, err
		})
		return err
	})
	if out == nil {
		out = []AuditEntry{}
	}
	return out, err
}
