# Shazydoc

Local-first Markdown notes. Notes live in the browser (IndexedDB) and the app works without an account. Accounts (M2: magic link or Google sign-in, up to 3 devices), cloud sync (M3), team workspaces with roles and a read-only MCP server for your own AI tools (M4) are optional and need PostgreSQL. A single Go binary embeds the static frontend.

Full plan: `docs/0001_roadmap.md`. Phase 1 milestones: `docs/0004_phase_1_task.md`.

## Run locally

Requires Node 22+ and Go 1.25+.

```sh
npm ci
npm run build          # bundle into web/dist (required before go run/build)
go run ./cmd/shazydoc  # http://localhost:8080
```

Use `npm run watch` to rebuild automatically while editing `web/js`. Change the port with `PORT=8099`.

Without `DATABASE_URL` the server runs in local mode: no accounts, the account button stays hidden.

### With accounts

```sh
docker compose up -d   # PostgreSQL 17 on 127.0.0.1:5432 (also creates shazydoc_test)
DATABASE_URL=postgres://shazydoc:shazydoc@localhost:5432/shazydoc?sslmode=disable \
PUBLIC_URL=http://localhost:8080 go run ./cmd/shazydoc
```

Migrations run on startup. With no `SMTP_HOST`, sign-in links are not emailed: the server logs them, so you can copy the link from the terminal. Copy it from the `link` field of the `dev mailer link` line, not from `body`: the body's `\n` escapes would end up in the token and the page says the link doesn't work.

## Tests

```sh
npm test               # tag parser, LWW, export (node --test)
go test ./...          # Go tag parser (same vectors), server & security headers, auth unit tests
npm audit

# Auth integration tests against a real database (they drop and recreate its public schema):
TEST_DATABASE_URL=postgres://shazydoc:shazydoc@localhost:5432/shazydoc_test?sslmode=disable go test -race ./...
```

Without `TEST_DATABASE_URL` the integration tests are skipped. CI runs them against a PostgreSQL service container.

The JS and Go tag parsers are tested against the same file: `shared/test-vectors/tags.json`. Change tag rules there first.

## Deploy (Dokploy)

1. In Dokploy, create an Application with this repo as the source and build type **Dockerfile** (path `Dockerfile`).
2. Container port `8080`. Optional env: `PORT`.
3. Domain `note.shaziadev.id`, with HTTPS enabled (Let's Encrypt via Dokploy's Traefik).
4. Deploy. The image has a `HEALTHCHECK` (`/shazydoc healthcheck` → `GET /healthz`).

The image build runs `npm test` and `go test` itself, so the build fails if tests are red.

The server sends HSTS, so this domain must always be served over HTTPS.

### Turning on accounts

Without `DATABASE_URL` the app stays in local mode, so an existing deploy keeps working unchanged.

1. In the same Dokploy project, create a **Database → PostgreSQL** service (PostgreSQL 16 or 17). Don't expose it publicly.
2. Copy its **Internal Connection URL** (looks like `postgresql://user:pass@<service-name>:5432/<db>`).
3. In the Shazydoc application, set the environment variables below and redeploy.
4. Check the logs: `migrations applied` (first deploy) then `accounts on`. If the database isn't reachable yet, the app still serves local mode and retries every 10 seconds.

| Variable | Required | Value |
| --- | --- | --- |
| `DATABASE_URL` | yes | Internal Connection URL from step 2. Setting it turns accounts on. |
| `PUBLIC_URL` | yes | `https://note.shaziadev.id` (no trailing path). Used for links in emails, the OAuth redirect and the CSRF origin check. |
| `TRUST_PROXY` | yes behind Traefik | `true`, so rate limits use the client IP from `X-Forwarded-For`. Leave unset if the app is reachable without the proxy. |
| `SMTP_HOST` | for real emails | Your SMTP server. Without it, sign-in links only appear in the logs (fine for testing, nobody else can sign in). |
| `SMTP_PORT` | no | Default `587` (STARTTLS) or `465` when `SMTP_TLS=tls`. |
| `SMTP_TLS` | no | `starttls` (default) or `tls` (implicit TLS). |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | usually | SMTP credentials. |
| `SMTP_FROM` | with `SMTP_HOST` | Sender, e.g. `Shazydoc <no-reply@shaziadev.id>`. |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | no | Set both to show "Continue with Google". OAuth client type **Web application**, authorized redirect URI `https://note.shaziadev.id/auth/google/callback`. |
| `SYNC_ALLOWED_EMAILS` | no | Comma-separated emails allowed to use cloud sync, e.g. your own while testing. Unset means every signed-in account can sync (until billing in M5 decides this). |
| `TEAM_ALLOWED_EMAILS` | no | Comma-separated emails allowed to create team workspaces. Unset means every account that can sync. New workspaces get the Pro Team plan (10 members) until billing in M5 sets plans. Invited members only need an account. |

Cloud sync needs no extra service: it uses the same database. The migration adds the `notes` and `note_history` tables on the next deploy. In the app, open the Account drawer and press **Turn on sync**; it downloads a backup of this browser's notes before uploading them.

Workspaces and the MCP server need nothing extra either: migration `0003_workspaces.sql` runs on the next deploy. Invites are emailed with the same SMTP settings (without SMTP the invite link is only in the logs, but the invited person also sees the invite in their Account drawer).

Payments are on hold: no payment integration is built yet. It will use an official payment gateway, chosen later (see `docs/0004_phase_1_task.md` M5).

## Connect your AI tools (MCP, read-only)

Shazydoc has a personal MCP server at `https://note.shaziadev.id/mcp`. It can only read your own synced personal notes (not workspace notes, not trash) with three tools: `list_docs`, `get_doc` and `search`. It can't change anything.

1. Turn on sync, then open the Account drawer, **AI access**, and create a token. It is shown once; copy it then.
2. Add the server to your client. Claude Code:

   ```sh
   claude mcp add --transport http shazydoc https://note.shaziadev.id/mcp --header "Authorization: Bearer shz_mcp_..."
   ```

   Other clients that support remote Streamable HTTP servers with custom headers usually take JSON like:

   ```json
   { "mcpServers": { "shazydoc": { "url": "https://note.shaziadev.id/mcp", "headers": { "Authorization": "Bearer shz_mcp_..." } } } }
   ```

3. Custom connectors in claude.ai and the Claude apps sign in with OAuth, which Shazydoc doesn't offer yet, so use a client that accepts a header.

Tokens expire (7 to 365 days), can be rotated or revoked any time in the same drawer, and are deleted with the account. Note content in responses sits between `<<<BEGIN UNTRUSTED NOTE DATA …>>>` markers so the AI treats it as data, not instructions.

Any SMTP provider works; the app only speaks plain SMTP. Put secrets in Dokploy's environment settings, never in the repo.

## Security notes

- CSP: `script-src 'self'`, no CDNs. Fonts are self-hosted.
- CodeMirror injects a `<style>`, so `index.html` is served with a random per-response nonce (the server replaces `__CSP_NONCE__`, `Cache-Control: no-store`).
- Mermaid (~5 MB) is downloaded only when a note has a ```` ```mermaid ```` block, rendered in the `/mermaid-frame.html` iframe with its own CSP and `securityLevel: 'strict'`, then shown as an `<img>`.
- Markdown is rendered by `markdown-it` with `html: false`, then DOMPurify.
- All npm versions are pinned exactly in `package.json` + `package-lock.json`.
- Accounts: sign-in tokens are 256-bit, stored only as SHA-256 hashes, single-use and valid for 15 minutes. Opening a link shows a confirm page; only the POST signs in, so email scanners that prefetch links don't burn them. Requests are rate limited per IP and per email, and the response is the same whether or not the email has an account.
- Session cookie `__Host-sd_session` (`HttpOnly; Secure; SameSite=Lax`), rotated on every sign-in. Every mutation checks the `Origin` header and a per-session CSRF token (`X-CSRF-Token`).
- At most 3 active devices per account. A 4th sign-in waits until a device is removed; removing a device revokes its session on the server immediately.
- Google sign-in uses state, PKCE (S256) and a nonce, and checks the `id_token` issuer, audience, expiry and `email_verified`.
- Workspaces: the server checks the caller's membership and role in the same transaction as every workspace read and write; the browser's workspace id and role are never trusted. Non-members get 404. Sensitive changes go to an append-only `audit_log` (database triggers block updates and deletes) without note content.
- MCP tokens are 256-bit, stored only as SHA-256 hashes, scoped to read, rate limited per token (60/min) and per IP, and checked against the same sync entitlement on every call. Browser requests from other origins are refused.
