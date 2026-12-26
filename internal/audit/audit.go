// Package audit writes the append-only audit log (docs/architecture/security-baseline.md §1C): who made a
// sensitive change, to what, and when. It never stores note content.
package audit

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgconn"
)

// Actions.
const (
	WorkspaceCreate       = "workspace.create"
	WorkspaceRename       = "workspace.rename"
	WorkspaceShareSetting = "workspace.share_setting"
	WorkspaceDelete       = "workspace.delete"
	MemberInvite          = "member.invite"
	InviteRevoke          = "invite.revoke"
	InviteAccept          = "invite.accept"
	InviteDecline         = "invite.decline"
	MemberRoleChange      = "member.role_change"
	MemberLensChange      = "member.lens_change"
	AIProposalCreate      = "ai_proposal.create"
	AIProposalDecide      = "ai_proposal.decide"
	FeedApprove           = "feed.approve_findings"
	MemberRemove          = "member.remove"
	MemberLeave           = "member.leave"
	NoteDeleteForever     = "note.delete_forever"
	NoteLargeEdit         = "note.large_edit"
	DeviceRevoke          = "device.revoke"
	MCPTokenCreate        = "mcp_token.create"
	MCPTokenRotate        = "mcp_token.rotate"
	MCPTokenRevoke        = "mcp_token.revoke"
	MCPTokenAccess        = "mcp_token.access"
	PlanGrant             = "plan.grant"
	PlanEnd               = "plan.end"
	AdminRevokeMCPTokens  = "admin.revoke_mcp_tokens"
	AdminSignOut          = "admin.sign_out"
	ShareCreate           = "share.create"
	ShareUpdate           = "share.update"
	ShareRevoke           = "share.revoke"
	SiteCreate            = "site.create"
	SiteUpdate            = "site.update"
	SiteTokenRotate       = "site.token_rotate"
	SiteDelete            = "site.delete"
	ArticlePublish        = "article.publish"
	ArticleUnpublish      = "article.unpublish"
	AccountDelete         = "account.delete"
)

// Entry is one row. Empty strings are stored as NULL.
type Entry struct {
	WorkspaceID  string
	ActorID      string
	Action       string
	TargetUserID string
	TargetEmail  string
	Detail       map[string]any // small facts only: roles, ids, counts
}

// Execer is a pool or a transaction. Log inside the transaction that makes
// the change, so the change and its record commit together.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func null(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Log appends e.
func Log(ctx context.Context, db Execer, e Entry) error {
	detail := []byte("{}")
	if len(e.Detail) > 0 {
		b, err := json.Marshal(e.Detail)
		if err != nil {
			return err
		}
		detail = b
	}
	_, err := db.Exec(ctx, `INSERT INTO audit_log (workspace_id, actor_id, action, target_user_id, target_email, detail)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		null(e.WorkspaceID), null(e.ActorID), e.Action, null(e.TargetUserID), null(e.TargetEmail), detail)
	return err
}
