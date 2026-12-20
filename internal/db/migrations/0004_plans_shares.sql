-- M5: plans. A subscription is one paid period of a plan for one user, set
-- by an admin (`shazydoc plan grant`) until a payment gateway is chosen.
-- No auto-debit: when ends_at passes, the account falls back to Free.
CREATE TABLE subscriptions (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plan        text NOT NULL CHECK (plan IN ('pro_individual', 'pro_team', 'enterprise')),
    period      text NOT NULL CHECK (period IN ('monthly', 'yearly', 'custom')),
    starts_at   timestamptz NOT NULL,
    ends_at     timestamptz NOT NULL CHECK (ends_at > starts_at),
    -- Where the subscription came from. Only 'admin' until payments exist;
    -- a gateway will add its own source plus a unique transaction id.
    source      text NOT NULL DEFAULT 'admin' CHECK (source IN ('admin')),
    note        text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
    created_at  timestamptz NOT NULL DEFAULT now(),
    canceled_at timestamptz
);
CREATE INDEX subscriptions_user ON subscriptions (user_id, ends_at DESC);

-- M6: public share links. One active link per note; revoking keeps the row
-- (revoked_at) so a slug is never reused.
CREATE TABLE share_links (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    slug       text NOT NULL UNIQUE CHECK (slug ~ '^[A-Za-z0-9_-]{22}$'),
    user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    note_id    text NOT NULL,
    noindex    boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz
);
CREATE UNIQUE INDEX share_links_one_active ON share_links (user_id, note_id) WHERE revoked_at IS NULL;
CREATE INDEX share_links_user ON share_links (user_id) WHERE revoked_at IS NULL;
