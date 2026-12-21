-- Images in notes, written as ![alt](img:<id>) where id is the SHA-256 of the
-- stored bytes (lower-case hex), so the same picture is stored once per scope.
-- Personal images belong to one account, workspace images to one workspace,
-- like notes and workspace_notes. An image no live note refers to any more is
-- deleted an hour after it was uploaded (on the scope's next upload).
CREATE TABLE images (
    user_id    uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id         text        NOT NULL CHECK (id ~ '^[0-9a-f]{64}$'),
    mime       text        NOT NULL CHECK (mime IN ('image/webp', 'image/jpeg', 'image/png', 'image/gif')),
    size       integer     NOT NULL CHECK (size > 0),
    data       bytea       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, id)
);

CREATE TABLE workspace_images (
    workspace_id uuid        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    id           text        NOT NULL CHECK (id ~ '^[0-9a-f]{64}$'),
    mime         text        NOT NULL CHECK (mime IN ('image/webp', 'image/jpeg', 'image/png', 'image/gif')),
    size         integer     NOT NULL CHECK (size > 0),
    data         bytea       NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    uploaded_by  uuid        REFERENCES users(id) ON DELETE SET NULL,
    PRIMARY KEY (workspace_id, id)
);
