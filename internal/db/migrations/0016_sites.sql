-- Publish personal notes to the user's own website. A site has one read-only
-- token (stored as a hash) that its build uses to read the articles, and may
-- have a deploy hook that is called when an article changes.
CREATE TABLE sites (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 60),
    token_hash   bytea NOT NULL UNIQUE,
    hint         text NOT NULL,
    hook_url     text NOT NULL DEFAULT '' CHECK (length(hook_url) <= 500),
    hook_branch  text NOT NULL DEFAULT 'main' CHECK (length(hook_branch) BETWEEN 1 AND 100),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);
CREATE INDEX sites_user ON sites (user_id);

-- An article is a copy of a note, taken when its owner publishes it. Editing
-- the note doesn't change it; publishing again does.
CREATE TABLE articles (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    site_id      uuid NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    note_id      text NOT NULL,
    slug         text NOT NULL CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$' AND length(slug) <= 100),
    title        text NOT NULL,
    description  text NOT NULL DEFAULT '',
    cover        text NOT NULL DEFAULT '', -- an id from images, or ''
    content_md   text NOT NULL,
    tags         text[] NOT NULL DEFAULT '{}',
    images       text[] NOT NULL DEFAULT '{}',
    note_sha256  text NOT NULL,            -- of the whole note as it was published
    published_on date NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (site_id, slug),
    UNIQUE (site_id, note_id)
);
CREATE INDEX articles_user_note ON articles (user_id, note_id);
