-- Personal MCP tool calls per account per UTC day, for plans with a daily cap
-- (the Free plan). Kept in the database so a restart or deploy doesn't reset it.
-- A day's row is made by its first call; older rows for that account go then.
CREATE TABLE mcp_daily_calls (
    user_id uuid    NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    day     date    NOT NULL,
    calls   integer NOT NULL CHECK (calls >= 0),
    PRIMARY KEY (user_id, day)
);
