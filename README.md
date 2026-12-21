# Shazydoc

Local-first Markdown notes. Notes live in the browser (IndexedDB) and the app works without an account. Accounts (M2: magic link or Google sign-in, 1 device on Free, up to 3 on paid plans), cloud sync (M3), team workspaces with roles and a personal MCP server for your own AI tools (M4; read-only or read & write), and the Phase 2 AI layer (Role Lens, AI Context Pack, review queue, workspace MCP servers and a CLI) are optional and need PostgreSQL. A single Go binary embeds the static frontend.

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
3. Domain `shazydoc.cloud`, with HTTPS enabled (Let's Encrypt via Dokploy's Traefik).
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
| `PUBLIC_URL` | yes | `https://shazydoc.cloud` (no trailing path). Used for links in emails, the OAuth redirect and the CSRF origin check. |
| `TRUST_PROXY` | yes behind Traefik | `true`, so rate limits use the client IP from `X-Forwarded-For`. Leave unset if the app is reachable without the proxy. |
| `SMTP_HOST` | for real emails | Your SMTP server. Without it, sign-in links only appear in the logs (fine for testing, nobody else can sign in). |
| `SMTP_PORT` | no | Default `587` (STARTTLS) or `465` when `SMTP_TLS=tls`. |
| `SMTP_TLS` | no | `starttls` (default) or `tls` (implicit TLS). |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | usually | SMTP credentials. |
| `SMTP_FROM` | with `SMTP_HOST` | Sender, e.g. `Shazydoc <no-reply@shazydoc.cloud>`. |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | no | Set both to show "Continue with Google". OAuth client type **Web application**, authorized redirect URI `https://shazydoc.cloud/auth/google/callback`. |
| `MIGRATE_DATABASE_URL` | recommended | URL of the database owner role, used only to run migrations at startup. Set it when `DATABASE_URL` uses the limited app role (see "Database roles"). |
| `REQUIRE_PLAN` | **yes, once you start granting plans** | `true` makes the big sync quota, share links and team workspaces need a plan (granted with `shazydoc plan grant`) or a listed email; everyone else gets the Free quota. Without it, empty `SYNC_ALLOWED_EMAILS` / `TEAM_ALLOWED_EMAILS` still mean everyone gets Pro Team features. |
| `ADMIN_CONTACT_URL` | no | `https://…` or `mailto:…` for the Enterprise "Chat with Admin" button and the "Report" link on shared pages. Unset disables the button and hides the link. |
| `SYNC_ALLOWED_EMAILS` | no | Comma-separated emails that get Pro Individual (sync and share links) without a subscription. Unset means every signed-in account, unless `REQUIRE_PLAN=true`. |
| `TEAM_ALLOWED_EMAILS` | no | Comma-separated emails that get Pro Team (team workspaces, 10 members) without a subscription. Unset means everyone, unless `REQUIRE_PLAN=true`. Invited members only need an account. |

Cloud sync needs no extra service: it uses the same database. The migration adds the `notes` and `note_history` tables on the next deploy. In the app, open the Account drawer and press **Turn on sync**; it offers to download a backup of this browser's notes before uploading them.

Built-in guide notes (`web/js/guide.js`) show under the `#guide` tag and in Ctrl/⌘ K search. They are read-only, live only in memory and are never saved, synced or included in backups. Update them when a feature changes.

Links between notes: type `[[` to pick a note in the same space (personal or one workspace). The link is stored as `[Title](note:<id>)`, so renaming a note keeps it working; **Linked from** under a note lists notes that link to it. Exports and share pages show only the link text. Code: `web/js/links.js`.

Templates: the template button next to **+** (or Ctrl/⌘ K, "Template") starts a note from one of 8 built-in templates (ADR, PRD, Gherkin feature, HLA, RFC, bug report, meeting notes, API contract), free on every plan. They live in `shared/templates/` (`index.json` plus one `.md` each); the web bundle and the Go MCP servers read the same files, and a note made from one starts with `template: <id>` frontmatter.

Images: paste a screenshot or drop a picture into a note. The browser resizes it (longest side 1600 px, WebP), keeps it in IndexedDB and writes `![alt](img:<sha256>)` in the note. With sync on, the app uploads the pictures the server doesn't have after it pushes notes (`/api/sync/images/...`, migration `0010_images.sql`, Postgres `bytea`, 2 MB per image), and another device downloads one when it shows it. A picture no live note uses is deleted from the server an hour after its upload. Share pages show a note's pictures; HTML and PDF exports embed them; the ZIP backup has them under `images/`, the JSON backup and `.md` export don't. Code: `web/js/images.js`, `internal/notesync/images.go`.

Version history (note menu → Version history) keeps an older version while you edit, at most one every 10 minutes per note and the newest 20 in this browser, plus versions that lost a sync conflict and ones replaced by an AI edit.

Workspaces and the MCP server need nothing extra either: migration `0003_workspaces.sql` runs on the next deploy. Invites are emailed with the same SMTP settings (without SMTP the invite link is only in the logs, but the invited person also sees the invite in their Account drawer).

Payments are on hold: no payment integration is built yet. It will use an official payment gateway, chosen later (see `docs/0004_phase_1_task.md` M5).

### Plans (set by an admin)

Until payments exist, you grant plans from the server. The image has no shell, so run the binary in the app container (it already has `DATABASE_URL`). Find the container with `docker ps --filter name=<your Dokploy app name>`.

```sh
docker exec <container> /shazydoc plan grant --email someone@example.com --plan pro_team --period yearly
docker exec <container> /shazydoc plan grant --email someone@example.com --plan enterprise --period custom --until 2027-12-31 --note "invoice 12"
docker exec <container> /shazydoc plan list --email someone@example.com
docker exec <container> /shazydoc plan end --email someone@example.com
```

Plans: `pro_individual`, `pro_team`, `enterprise`. Periods: `monthly` (default), `yearly`, or `custom` with `--until YYYY-MM-DD`. The person must have signed in once. Granting the same plan again adds a period after the current one. When a plan ends the account is on Free again: its synced notes stay readable, editable and exportable, but it can't add notes past the Free quota, and its workspaces become read-only.

The Free plan includes cloud sync for up to 50 notes or 1 MB on 1 device (3 devices if the account is in a paid team workspace) and personal MCP with 1 token and 100 tool calls a day. Images in notes count apart from that: 10 MB of synced images on Free, 500 MB on paid plans, and 500 MB per workspace (`ImageBytes`, `MaxScopeImageBytes`). Paid plans get 20,000 notes, 200 MB and 3 devices with no daily MCP cap. The numbers are `FreeQuota` and `PaidQuota` in `internal/billing/billing.go`. The daily MCP count is stored in Postgres (`mcp_daily_calls`, migration 0009), so restarts and deploys don't reset it; it starts again at 00:00 UTC. Set `REQUIRE_PLAN=true` once you rely on this. Pro prices on the pricing page show "Price coming soon" until you set them in `PRICES` in `web/js/planui.js`.

### Share links and account data

Pro users can share a synced note from the note menu (**Share link…**). The link `https://shazydoc.cloud/p/<slug>` shows a read-only page, hidden from search engines unless they turn that off, and stops working when they press **Stop sharing**, trash the note, or their plan ends. Workspace notes can be shared too: the owner picks **Who can share links** in the workspace's settings (owners only, the default, or owners and editors; viewers never). A workspace link leaves out role-only blocks, stops when its maker leaves the workspace or can no longer share there, when the note is trashed, or when the workspace's plan ends, and the owner can see and stop every link of the workspace. In the Account drawer, **Export account data** downloads everything the server stores for the account, and **Delete account** removes it for good.

### Database roles (least privilege)

By default the app uses one database user for everything. To keep the running app from changing the schema or the audit log, give it its own role and keep the Dokploy user for migrations:

1. Open a shell in the Postgres service (Dokploy: the database, **Terminal**, or `docker exec -it <postgres container> psql -U <user> <db>`) and create the role:

   ```sql
   CREATE ROLE shazydoc_app LOGIN PASSWORD 'a-long-random-password';
   ```

2. Copy `scripts/db-roles.sql` to the server and run it as the current (owner) user, against the app's database:

   ```sh
   docker exec -i <postgres container> sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v app=shazydoc_app' < scripts/db-roles.sql
   ```

3. In the app's environment set `MIGRATE_DATABASE_URL` to the current URL and `DATABASE_URL` to the same URL with `shazydoc_app` and its password. Redeploy.

New tables from later migrations get the same rights automatically. Run step 2 again after restoring a backup into a new database.

### Backups

`scripts/backup.sh` dumps the database, encrypts the file with a passphrase (gpg, AES-256), checks that it decrypts, and keeps 14 days of copies. It runs on the VPS host and needs only `docker` and `gpg` there.

1. Make a passphrase and keep a copy outside the VPS (a password manager). Without it the backups can't be read.

   ```sh
   sudo mkdir -p /etc/shazydoc && openssl rand -base64 32 | sudo tee /etc/shazydoc/backup-pass >/dev/null && sudo chmod 600 /etc/shazydoc/backup-pass
   ```

2. Copy `scripts/backup.sh` and `scripts/restore.sh` to `/opt/shazydoc/`, find the Postgres container name with `docker ps`, and try one backup:

   ```sh
   sudo PG_CONTAINER=<postgres container> BACKUP_PASSPHRASE_FILE=/etc/shazydoc/backup-pass /opt/shazydoc/backup.sh
   ```

3. Run it daily with cron (`sudo crontab -e`). The Dokploy container name can change on redeploy, so look it up each time:

   ```
   30 3 * * * PG_CONTAINER=$(docker ps --format '{{.Names}}' --filter name=<postgres service name> | head -1) BACKUP_PASSPHRASE_FILE=/etc/shazydoc/backup-pass /opt/shazydoc/backup.sh >> /var/log/shazydoc-backup.log 2>&1
   ```

4. Off the VPS: install `rclone`, configure a remote (S3, B2, Google Drive), and add `RCLONE_REMOTE=<remote>:<bucket>/shazydoc` to the cron line. The files are already encrypted.

**Restore test** (do it once now, then every few months): restore the newest file into a scratch database and compare the counts with production.

```sh
sudo PG_CONTAINER=<postgres container> BACKUP_PASSPHRASE_FILE=/etc/shazydoc/backup-pass \
  /opt/shazydoc/restore.sh /var/backups/shazydoc/<newest>.dump.gpg shazydoc_restore_test
docker exec <postgres container> sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "SELECT count(*) FROM users; SELECT count(*) FROM notes"'
docker exec <postgres container> sh -c 'dropdb -U "$POSTGRES_USER" shazydoc_restore_test'
```

`restore.sh` refuses a database that already has tables. For a real recovery, restore into a new database, check it, then point `DATABASE_URL` at it and run "Database roles" step 2 again.

## Connect your AI tools (MCP)

Shazydoc has a personal MCP server at `https://shazydoc.cloud/mcp` for your own synced personal notes (not workspace notes, not trash). You pick the access when you create a token:

- **Read-only:** `list_docs`, `get_doc` and `search`. It can't change anything. Tokens made before read & write existed stay read-only.
- **Read & write:** the same, plus `create_doc` (a new note from Markdown) and `update_doc` (replace a note's whole content). The version an edit replaces is saved to the note's history (shown as "before AI edit"), so you can restore it from the note's menu. No tool deletes, trashes or pins a note or changes a setting. Notes over 100 KB can't be edited this way.

Every MCP endpoint (personal, read & feedback and developer) also has `list_templates` and `get_template`, so an agent can write an ADR, PRD, Gherkin feature or other note in the same layout as the app's templates.

Migration `0006_mcp_write.sql` adds the new scope on the next deploy; there are no new environment variables.

This works on every plan; Free includes 1 personal token and 100 tool calls a day (only `tools/call` counts, reset at 00:00 UTC; Account, AI access shows today's count), and notes an AI creates count toward the sync quota.

1. Turn on sync, then open the Account drawer, **AI access**, pick *read-only* or *read & write*, and create a token. It is shown once; copy it then.
2. Add the server to your client. Claude Code:

   ```sh
   claude mcp add --transport http shazydoc https://shazydoc.cloud/mcp --header "Authorization: Bearer shz_mcp_..."
   ```

   Other clients that support remote Streamable HTTP servers with custom headers usually take JSON like:

   ```json
   { "mcpServers": { "shazydoc": { "url": "https://shazydoc.cloud/mcp", "headers": { "Authorization": "Bearer shz_mcp_..." } } } }
   ```

3. Custom connectors in claude.ai and the Claude apps sign in with OAuth, which Shazydoc doesn't offer yet, so use a client that accepts a header.

Tokens expire (7 to 365 days), can be rotated or revoked any time in the same drawer, and are deleted with the account. Note content in responses sits between `<<<BEGIN UNTRUSTED NOTE DATA …>>>` markers so the AI treats it as data, not instructions.

Any SMTP provider works; the app only speaks plain SMTP. Put secrets in Dokploy's environment settings, never in the repo (`.env` files are git-ignored). Turn on GitHub secret scanning for the repository (Settings → Code security).

## Workspace AI (Phase 2)

Migration `0005_phase2.sql` runs on the next deploy; there are no new server environment variables. Everything here needs a paid workspace plan (a `free` workspace is read-only and gets no AI access).

**Role Lens.** A note's frontmatter decides who sees it (`status`, `roles`, `ai_safe`, `last_verified`), and `<!-- role:backend-only -->` … `<!-- /role:backend-only -->` blocks are visible to that lens only. The owner sets each member's lens (e.g. `backend`, `frontend`, `marketing`) in Manage workspace. Viewers get only verified notes for their lens, filtered on the server; drafts never reach their browser. Only the workspace owner can mark a note verified, turn on `ai_safe` or change `last_verified`. When an editor changes a verified note (by hand or by accepting an AI proposal), the server sets it back to `needs_review` and keeps the verified version in history (migration 0008); viewers and AI feeds lose it until the owner verifies it again.

**AI Context Pack.** Export → *AI Context Pack…* builds a paste-ready `.md` for one lens, with an optional instruction header, freshness dates and a size/token estimate. If the secret scanner finds something that looks like a key, copy and download wait until you tick that you checked it.

**Workspace AI tokens.** In the Account drawer → AI access, pick the access:

| Access | Endpoint | What the AI can do |
| :--- | :--- | :--- |
| Personal (read, or read & write) | `/mcp` | Read your own personal notes; a read & write token can also create and edit them, with the old version kept in history. |
| Read & Feedback | `/mcp/feedback`, `/feed/<token>` | `list_docs`, `get_doc`, `search_context` over verified + `ai_safe` notes of your lens, and `flag_mismatch`. |
| Developer | `/mcp/developer`, CLI | `list_docs`, `get_doc`, `search`, `propose_update` (needs `base_version`) and `flag_mismatch`, over your lens. Owners and editors only. |

A token is bound to the workspace, you, your lens and its scope; a `role` or `lens` argument from the AI is ignored. Changing your role or lens, or leaving the workspace, revokes your workspace tokens. Up to 10 active tokens per account. Proposals are limited to 20 an hour per token, reports to 30, and a workspace queue holds at most 200 open items.

```sh
claude mcp add --transport http shazydoc-developer https://shazydoc.cloud/mcp/developer --header "Authorization: Bearer shz_mcp_..."
```

**Review queue.** Manage workspace → *AI review queue* shows each proposal as a diff (hidden Unicode such as zero-width and bidi characters is shown as `U+XXXX`) and each mismatch report. Accepting writes the new version as you; if the note changed since the AI read it, the proposal is marked out of date instead. The AI never writes a note directly and can't verify one.

**Read-Only Feed.** A Read & Feedback token also gives a feed URL that returns the pack as `text/markdown` (`Cache-Control: no-store`, `X-Robots-Tag: noindex`). `Authorization: Bearer` on `/feed` is preferred; `/feed/<token>` is for tools that only take a URL. When the scanner finds something, the feed answers 423 until the token's owner checks it under *Feed check* and approves it. Reads are logged per token without content.

**CLI.** The same binary is the CLI:

```sh
export SHAZYDOC_URL=https://shazydoc.cloud SHAZYDOC_TOKEN=shz_mcp_...   # a Developer token
shazydoc pull --role backend          # writes ./shazydoc-docs/*.md; --role only checks the token's lens
shazydoc propose shazydoc-docs/checkout-api-01abcdef.md --message "New /v2 path"
shazydoc pack --out context.md        # verified + ai_safe only; --include-drafts, --no-header, --reviewed
```

The CLI only reads and writes inside the current folder (no `../`, no symlinks out of it), keeps local edits on the next pull unless `--force`, and sends the token only over HTTPS (plain HTTP for localhost).

Not built yet: GitHub one-way sync (P2.6).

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
- Share pages (`/p/<slug>`) use the same CSP, fetch the note without cookies and render it like exports; `noindex` by default; 120 requests a minute per IP. The full Phase 1 security gate is in `docs/0004_phase_1_task.md` M6.
- Cloud mode is not end-to-end encrypted, and local mode keeps notes in the browser profile; the app says both in the Account drawer.
- MCP tokens are 256-bit, stored only as SHA-256 hashes, scoped (personal read, workspace Read & Feedback, or workspace Developer), rate limited per token (60/min) and per IP, and checked against the same entitlement and workspace membership on every call. Browser requests from other origins are refused.
- AI writes only ever create proposals in the review queue. The owner-only verify lock is enforced in the sync code, so no client (AI or not) can verify around it.
