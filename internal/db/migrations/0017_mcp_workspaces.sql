-- Workspace access for connected apps (OAuth grants on /mcp): one row per
-- workspace the user turned on for the app. No row is "off". An app only
-- reads or proposes in a workspace; it never writes there.
CREATE TABLE mcp_workspace_access (
    token_id     uuid NOT NULL REFERENCES mcp_tokens(id) ON DELETE CASCADE,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    access       text NOT NULL CHECK (access IN ('read', 'propose')),
    PRIMARY KEY (token_id, workspace_id)
);
CREATE INDEX mcp_workspace_access_workspace ON mcp_workspace_access (workspace_id);

-- What the user picked on the consent page, {workspace id: access}, until
-- the app exchanges the code.
ALTER TABLE oauth_codes ADD COLUMN workspaces jsonb NOT NULL DEFAULT '{}';

-- An AI can suggest a new note in a workspace too.
ALTER TABLE ai_proposals DROP CONSTRAINT ai_proposals_kind_check;
ALTER TABLE ai_proposals
    ADD CONSTRAINT ai_proposals_kind_check CHECK (kind IN ('update', 'mismatch', 'create'));

-- An article can come from a note in a workspace its publisher owns.
ALTER TABLE articles ADD COLUMN workspace_id uuid REFERENCES workspaces(id) ON DELETE CASCADE;
CREATE INDEX articles_workspace_note ON articles (workspace_id, note_id) WHERE workspace_id IS NOT NULL;
