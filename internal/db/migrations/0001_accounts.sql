-- M2: accounts, sessions, magic links, devices.
CREATE TABLE users (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email       text NOT NULL UNIQUE CHECK (email = lower(email) AND length(email) <= 254),
    name        text NOT NULL DEFAULT '',
    google_sub  text UNIQUE,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- A device is one signed-in browser. It is active while revoked_at is NULL and
-- it has a live session. Max. 3 active devices per user (enforced in Go).
CREATE TABLE devices (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_name  text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    revoked_at   timestamptz
);
CREATE INDEX devices_user_active ON devices (user_id) WHERE revoked_at IS NULL;

-- token_hash = sha256(cookie token). The raw token is never stored.
-- device_id is NULL while the session waits for a free device slot.
CREATE TABLE sessions (
    token_hash   bytea PRIMARY KEY,
    user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id    uuid REFERENCES devices(id) ON DELETE CASCADE,
    csrf_token   text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz
);
CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_device ON sessions (device_id);

-- token_hash = sha256(link token). Single use: used_at is set atomically.
CREATE TABLE magic_links (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash  bytea NOT NULL UNIQUE,
    email       text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz
);
CREATE INDEX magic_links_email_created ON magic_links (email, created_at);
