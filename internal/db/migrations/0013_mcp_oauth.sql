-- OAuth for the personal MCP endpoint (/mcp): an MCP client such as
-- claude.ai signs the user in and gets a token, instead of a pasted one.
-- A grant is an mcp_tokens row (scope read or write), so it counts toward
-- the plan's personal token limit and shows in AI access with Revoke.

-- A client is either registered here (dynamic client registration) or
-- known by a metadata document at its https client_id (fetched and cached).
CREATE TABLE oauth_clients (
    id            text PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 512),
    kind          text NOT NULL CHECK (kind IN ('registered', 'metadata')),
    client_name   text NOT NULL CHECK (length(client_name) BETWEEN 1 AND 100),
    redirect_uris text[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 5),
    secret_hash   bytea,
    created_at    timestamptz NOT NULL DEFAULT now(),
    fetched_at    timestamptz NOT NULL DEFAULT now()
);

-- Authorization codes live a few minutes and work once. A second use
-- revokes the grant the first one made.
CREATE TABLE oauth_codes (
    code_hash      bytea PRIMARY KEY,
    client_id      text NOT NULL REFERENCES oauth_clients (id) ON DELETE CASCADE,
    user_id        uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    redirect_uri   text NOT NULL,
    code_challenge text NOT NULL,
    scope          text NOT NULL CHECK (scope IN ('read', 'write')),
    created_at     timestamptz NOT NULL,
    expires_at     timestamptz NOT NULL,
    used_at        timestamptz,
    token_id       uuid REFERENCES mcp_tokens (id) ON DELETE SET NULL
);
CREATE INDEX oauth_codes_expires ON oauth_codes (expires_at);

-- For a grant, token_hash is the current access token (short-lived, until
-- access_expires_at) and refresh_hash the current refresh token. Each
-- refresh replaces both; prev_refresh_hash catches a reused refresh token.
ALTER TABLE mcp_tokens
    ADD COLUMN oauth_client_id   text REFERENCES oauth_clients (id) ON DELETE SET NULL,
    ADD COLUMN access_expires_at timestamptz,
    ADD COLUMN refresh_hash      bytea UNIQUE,
    ADD COLUMN prev_refresh_hash bytea;
CREATE INDEX mcp_tokens_prev_refresh ON mcp_tokens (prev_refresh_hash) WHERE prev_refresh_hash IS NOT NULL;
