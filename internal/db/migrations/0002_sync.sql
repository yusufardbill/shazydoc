-- M3: cloud sync. Same note fields as the browser's IndexedDB store
-- (docs/0002 §3A), owned by one user until workspaces arrive in M4.
CREATE SEQUENCE notes_seq;

CREATE TABLE notes (
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id           text NOT NULL CHECK (id ~ '^[A-Za-z0-9-]{8,64}$'),
    workspace_id uuid,
    title        text NOT NULL DEFAULT '',
    snippet      text NOT NULL DEFAULT '',
    content_md   text NOT NULL DEFAULT '',
    is_pinned    boolean NOT NULL DEFAULT false,
    is_trashed   boolean NOT NULL DEFAULT false,
    updated_at   timestamptz NOT NULL,
    deleted_at   timestamptz,
    version      integer NOT NULL CHECK (version >= 1),
    -- seq orders changes for pull. Writes for one user are serialized, so a
    -- user's seq values become visible in order.
    seq          bigint NOT NULL DEFAULT nextval('notes_seq'),
    PRIMARY KEY (user_id, id)
);
CREATE INDEX notes_user_seq ON notes (user_id, seq);

-- Versions that lost a last-write-wins conflict, never silently dropped.
CREATE TABLE note_history (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    note_id     text NOT NULL,
    title       text NOT NULL,
    content_md  text NOT NULL,
    version     integer NOT NULL,
    updated_at  timestamptz NOT NULL,
    saved_at    timestamptz NOT NULL DEFAULT now(),
    reason      text NOT NULL CHECK (reason IN ('conflict', 'restore'))
);
CREATE INDEX note_history_note ON note_history (user_id, note_id, saved_at DESC);
