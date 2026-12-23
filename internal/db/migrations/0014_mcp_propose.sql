-- "Propose only" personal MCP tokens: an agent's new notes, edits and
-- mismatch reports wait in the user's own AI review queue (ai_proposals
-- rows with user_id instead of workspace_id) until the user accepts them.

ALTER TABLE mcp_tokens DROP CONSTRAINT mcp_tokens_scope_check;
ALTER TABLE mcp_tokens
    ADD CONSTRAINT mcp_tokens_scope_check CHECK (
        (scope IN ('read', 'write', 'propose') AND workspace_id IS NULL) OR
        (scope IN ('feedback', 'developer') AND workspace_id IS NOT NULL));

ALTER TABLE oauth_codes DROP CONSTRAINT oauth_codes_scope_check;
ALTER TABLE oauth_codes
    ADD CONSTRAINT oauth_codes_scope_check CHECK (scope IN ('read', 'write', 'propose'));

-- A proposal belongs to exactly one queue: a workspace's or one user's.
-- 'create' (a new note) is personal only; its note_id is the id the note
-- gets when accepted.
ALTER TABLE ai_proposals
    ALTER COLUMN workspace_id DROP NOT NULL,
    ADD COLUMN user_id uuid REFERENCES users (id) ON DELETE CASCADE,
    ADD CONSTRAINT ai_proposals_queue_check CHECK ((workspace_id IS NULL) <> (user_id IS NULL));
ALTER TABLE ai_proposals DROP CONSTRAINT ai_proposals_kind_check;
ALTER TABLE ai_proposals
    ADD CONSTRAINT ai_proposals_kind_check CHECK (
        kind IN ('update', 'mismatch') OR (kind = 'create' AND workspace_id IS NULL));
CREATE INDEX ai_proposals_personal_open ON ai_proposals (user_id, created_at DESC)
    WHERE status = 'open' AND user_id IS NOT NULL;
