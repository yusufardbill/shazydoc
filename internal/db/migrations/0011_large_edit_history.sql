-- An edit by a workspace member other than the owner that removes most of a
-- note (the new text is less than half as long, or empty) keeps the old text
-- in workspace_note_history with reason 'large_edit'.
ALTER TABLE workspace_note_history DROP CONSTRAINT workspace_note_history_reason_check;
ALTER TABLE workspace_note_history
    ADD CONSTRAINT workspace_note_history_reason_check CHECK (reason IN ('conflict', 'restore', 'verified', 'large_edit'));
