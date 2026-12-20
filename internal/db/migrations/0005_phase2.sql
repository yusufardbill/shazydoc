-- Phase 2: Role Lens, scoped AI tokens and the AI review queue
-- (docs/0005, docs/0001 §2).

-- Each member reads the workspace through a lens (a role slug such as
-- "backend"). '' means no lens: role blocks are hidden from viewers. Writers
-- always sync the full canonical note so hidden blocks are never lost.
ALTER TABLE workspace_members
    ADD COLUMN lens text NOT NULL DEFAULT ''
    CHECK (lens ~ '^([a-z][a-z0-9_-]{0,31})?$');

-- Scoped role tokens. 'read' is the personal read-only MCP from M4.
-- 'feedback' (Read & Feedback MCP and the Read-Only Feed) and 'developer'
-- (Developer Two-Way MCP and the CLI) are bound to one workspace and to the
-- member's lens when the token was made.
ALTER TABLE mcp_tokens DROP CONSTRAINT mcp_tokens_scope_check;
ALTER TABLE mcp_tokens
    ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE,
    ADD COLUMN lens text NOT NULL DEFAULT '' CHECK (lens ~ '^([a-z][a-z0-9_-]{0,31})?$'),
    -- Secret-scanner findings the token's owner approved for the feed,
    -- stored as fingerprints, never values.
    ADD COLUMN approved_findings text[] NOT NULL DEFAULT '{}',
    ADD CONSTRAINT mcp_tokens_scope_check CHECK (
        (scope = 'read' AND workspace_id IS NULL) OR
        (scope IN ('feedback', 'developer') AND workspace_id IS NOT NULL));
CREATE INDEX mcp_tokens_workspace ON mcp_tokens (workspace_id) WHERE workspace_id IS NOT NULL;

-- propose_update drafts and flag_mismatch reports wait here for a human.
-- content_md is the full canonical note the proposal would write (hidden
-- blocks merged back), so accepting it never loses another role's text.
CREATE TABLE ai_proposals (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    note_id         text NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('update', 'mismatch')),
    base_version    integer NOT NULL CHECK (base_version >= 0),
    base_content_md text NOT NULL DEFAULT '',
    content_md      text NOT NULL DEFAULT '',
    message         text NOT NULL DEFAULT '' CHECK (length(message) <= 2000),
    author_type     text NOT NULL CHECK (author_type IN ('ai-agent', 'human')),
    author_id       uuid REFERENCES users(id) ON DELETE SET NULL,
    token_id        uuid REFERENCES mcp_tokens(id) ON DELETE SET NULL,
    lens            text NOT NULL DEFAULT '',
    findings        jsonb NOT NULL DEFAULT '[]',
    status          text NOT NULL DEFAULT 'open'
                    CHECK (status IN ('open', 'accepted', 'rejected', 'resolved', 'stale')),
    decided_by      uuid REFERENCES users(id) ON DELETE SET NULL,
    decided_at      timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ai_proposals_open ON ai_proposals (workspace_id, created_at DESC) WHERE status = 'open';
CREATE INDEX ai_proposals_token ON ai_proposals (token_id, created_at DESC);
