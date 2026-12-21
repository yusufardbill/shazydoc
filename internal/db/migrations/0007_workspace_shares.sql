-- Share links for workspace notes. A link with workspace_id points at
-- workspace_notes (workspace_id, note_id); user_id is the member who made it.
-- One active link per note: per account for personal notes, per workspace for
-- workspace notes.
ALTER TABLE share_links ADD COLUMN workspace_id uuid REFERENCES workspaces (id) ON DELETE CASCADE;

DROP INDEX share_links_one_active;
CREATE UNIQUE INDEX share_links_one_active ON share_links (user_id, note_id)
    WHERE revoked_at IS NULL AND workspace_id IS NULL;
CREATE UNIQUE INDEX share_links_ws_one_active ON share_links (workspace_id, note_id)
    WHERE revoked_at IS NULL AND workspace_id IS NOT NULL;

-- Who may make share links in a workspace: the owner only, or the owner and
-- editors. Viewers never can.
ALTER TABLE workspaces ADD COLUMN share_role text NOT NULL DEFAULT 'owner'
    CHECK (share_role IN ('owner', 'editor'));
