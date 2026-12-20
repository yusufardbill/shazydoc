-- Personal MCP tokens can be read-only ('read') or read-write ('write').
-- A 'write' token may create notes and replace a note's content; the version
-- it replaces is kept in note_history with reason 'ai_edit'. It can't delete,
-- trash, pin or change settings. Existing tokens stay 'read'.
ALTER TABLE mcp_tokens DROP CONSTRAINT mcp_tokens_scope_check;
ALTER TABLE mcp_tokens
    ADD CONSTRAINT mcp_tokens_scope_check CHECK (
        (scope IN ('read', 'write') AND workspace_id IS NULL) OR
        (scope IN ('feedback', 'developer') AND workspace_id IS NOT NULL));

ALTER TABLE note_history DROP CONSTRAINT note_history_reason_check;
ALTER TABLE note_history
    ADD CONSTRAINT note_history_reason_check CHECK (reason IN ('conflict', 'restore', 'ai_edit'));
