-- Accepting an AI proposal keeps the text it replaced in
-- workspace_note_history with reason 'ai_edit', as MCP edits of personal
-- notes already do.
ALTER TABLE workspace_note_history DROP CONSTRAINT workspace_note_history_reason_check;
ALTER TABLE workspace_note_history
    ADD CONSTRAINT workspace_note_history_reason_check CHECK (reason IN ('conflict', 'restore', 'verified', 'large_edit', 'ai_edit'));
