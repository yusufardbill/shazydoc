-- M4: shared workspaces (Pro Team) with roles, email invites, workspace
-- notes, an append-only audit log, and personal read-only MCP tokens.

CREATE TABLE workspaces (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name       text NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    owner_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- Set at creation until billing (M5) manages it.
    plan       text NOT NULL CHECK (plan IN ('free', 'pro_individual', 'pro_team', 'enterprise')),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX workspaces_owner ON workspaces (owner_id);

CREATE TABLE workspace_members (
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role         text NOT NULL CHECK (role IN ('owner', 'editor', 'viewer')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, user_id)
);
CREATE INDEX workspace_members_user ON workspace_members (user_id);
CREATE UNIQUE INDEX workspace_members_one_owner ON workspace_members (workspace_id) WHERE role = 'owner';

-- An invite is for an email address. Signing in with that address (magic
-- link or Google) proves it, so the invite needs no secret token. Accepting,
-- declining or revoking deletes the row; the audit log keeps the record.
CREATE TABLE workspace_invites (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    email        text NOT NULL CHECK (email = lower(email) AND length(email) <= 254),
    role         text NOT NULL CHECK (role IN ('editor', 'viewer')),
    invited_by   uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL
);
CREATE UNIQUE INDEX workspace_invites_once ON workspace_invites (workspace_id, email);
CREATE INDEX workspace_invites_email ON workspace_invites (email);

-- Workspace notes: same fields and sync rules as notes (0002), owned by the
-- workspace instead of one user.
CREATE TABLE workspace_notes (
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    id           text NOT NULL CHECK (id ~ '^[A-Za-z0-9-]{8,64}$'),
    title        text NOT NULL DEFAULT '',
    snippet      text NOT NULL DEFAULT '',
    content_md   text NOT NULL DEFAULT '',
    is_pinned    boolean NOT NULL DEFAULT false,
    is_trashed   boolean NOT NULL DEFAULT false,
    updated_at   timestamptz NOT NULL,
    deleted_at   timestamptz,
    version      integer NOT NULL CHECK (version >= 1),
    updated_by   uuid REFERENCES users(id) ON DELETE SET NULL,
    seq          bigint NOT NULL DEFAULT nextval('notes_seq'),
    PRIMARY KEY (workspace_id, id)
);
CREATE INDEX workspace_notes_seq ON workspace_notes (workspace_id, seq);

CREATE TABLE workspace_note_history (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    note_id      text NOT NULL,
    title        text NOT NULL,
    content_md   text NOT NULL,
    version      integer NOT NULL,
    updated_at   timestamptz NOT NULL,
    saved_at     timestamptz NOT NULL DEFAULT now(),
    reason       text NOT NULL CHECK (reason IN ('conflict', 'restore'))
);
CREATE INDEX workspace_note_history_note ON workspace_note_history (workspace_id, note_id, saved_at DESC);

-- Sensitive changes (docs/0006 §1C). Never note content. No foreign keys, so
-- rows outlive the users and workspaces they mention; the trigger below
-- makes the table append-only.
CREATE TABLE audit_log (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    created_at     timestamptz NOT NULL DEFAULT now(),
    workspace_id   uuid,
    actor_id       uuid,
    action         text NOT NULL,
    target_user_id uuid,
    target_email   text,
    detail         jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX audit_log_workspace ON audit_log (workspace_id, id DESC);
CREATE INDEX audit_log_actor ON audit_log (actor_id, id DESC);

CREATE FUNCTION audit_log_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only';
END
$$;
CREATE TRIGGER audit_log_no_change BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION audit_log_append_only();

-- Personal MCP tokens: read-only access to the owner's own cloud notes.
-- token_hash = sha256(token); the token itself is shown once and never stored.
CREATE TABLE mcp_tokens (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    scope        text NOT NULL DEFAULT 'read' CHECK (scope = 'read'),
    token_hash   bytea NOT NULL UNIQUE,
    hint         text NOT NULL, -- last 4 characters, to tell tokens apart
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_used_at timestamptz,
    revoked_at   timestamptz
);
CREATE INDEX mcp_tokens_user ON mcp_tokens (user_id);
