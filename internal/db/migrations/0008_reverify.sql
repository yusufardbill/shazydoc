-- An edit by a workspace member other than the owner sends a verified note
-- back to needs_review until the owner verifies it again. The verified version it
-- replaced is kept in workspace_note_history with reason 'verified'.
ALTER TABLE workspace_note_history DROP CONSTRAINT workspace_note_history_reason_check;
ALTER TABLE workspace_note_history
    ADD CONSTRAINT workspace_note_history_reason_check CHECK (reason IN ('conflict', 'restore', 'verified'));
