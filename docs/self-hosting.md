# Self-hosting

Shazydoc ships as one Docker image. These steps use Dokploy, but any host that builds the `Dockerfile` and puts HTTPS in front of port 8080 works. Replace `shazydoc.cloud` with your own domain.

## Deploy (Dokploy)

1. In Dokploy, create an Application with this repo as the source and build type **Dockerfile** (path `Dockerfile`).
2. Container port `8080`. Optional env: `PORT`.
3. Domain `shazydoc.cloud`, with HTTPS enabled (Let's Encrypt via Dokploy's Traefik).
4. Deploy. The image has a `HEALTHCHECK` (`/shazydoc healthcheck` → `GET /healthz`).

The image build runs `npm test` and `go test` itself, so the build fails if tests are red.

The server sends HSTS, so this domain must always be served over HTTPS.

## Turning on accounts

Without `DATABASE_URL` the app stays in local mode, so an existing deploy keeps working unchanged.

1. In the same Dokploy project, create a **Database → PostgreSQL** service (PostgreSQL 16 or 17). Don't expose it publicly.
2. Copy its **Internal Connection URL** (looks like `postgresql://user:pass@<service-name>:5432/<db>`).
3. In the Shazydoc application, set the environment variables below and redeploy.
4. Check the logs: `migrations applied` (first deploy) then `accounts on`. If the database isn't reachable yet, the app still serves local mode and retries every 10 seconds.

| Variable | Required | Value |
| --- | --- | --- |
| `DATABASE_URL` | yes | Internal Connection URL from step 2. Setting it turns accounts on. |
| `PUBLIC_URL` | yes | `https://shazydoc.cloud` (no trailing path). Used for links in emails, the Google OAuth redirect, the CSRF origin check, link previews (`og:image`) and the MCP OAuth metadata (`https` needed for claude.ai connectors). |
| `TRUST_PROXY` | yes behind Traefik | `true`, so rate limits use the client IP from `X-Forwarded-For`. Leave unset if the app is reachable without the proxy. |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | yes, unless `PUBLIC_URL` is localhost | Google is the only way to sign in, so the server stops at startup without them. OAuth client type **Web application**, authorized redirect URI `https://shazydoc.cloud/auth/google/callback`. On Google's **Audience** page the app must be **In production**: while it is in testing, only the test users you list can sign in. |
| `SMTP_HOST` | no | Your SMTP server, used only to email workspace invites. Without it no email is sent; the invited person still sees the invite under Account after signing in. |
| `SMTP_PORT` | no | Default `587` (STARTTLS) or `465` when `SMTP_TLS=tls`. |
| `SMTP_TLS` | no | `starttls` (default) or `tls` (implicit TLS). |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | usually, with `SMTP_HOST` | SMTP credentials. |
| `SMTP_FROM` | with `SMTP_HOST` | Sender, e.g. `Shazydoc <no-reply@shazydoc.cloud>`. |
| `MIGRATE_DATABASE_URL` | recommended | URL of the database owner role, used only to run migrations at startup. Set it when `DATABASE_URL` uses the limited app role (see "Database roles"). |
| `REQUIRE_PLAN` | **yes, once you start granting plans** | `true` makes the big sync quota, share links and team workspaces need a plan (granted with `shazydoc plan grant`) or a listed email; everyone else gets the Free quota. Without it, empty `SYNC_ALLOWED_EMAILS` / `TEAM_ALLOWED_EMAILS` still mean everyone gets Pro Team features. |
| `ADMIN_CONTACT_URL` | no | `https://…` or `mailto:…` for the Enterprise "Chat with Admin" button and the "Report" link on shared pages. Unset disables the button and hides the link. |
| `LEGAL_CONTACT_URL` | before Google verification | `mailto:…` or `https://…` shown as the contact on `/privacy` and `/terms`. Falls back to `ADMIN_CONTACT_URL`; with neither, the pages say no contact is published yet. |
| `MEDAMA_URL` | no | Base URL of your [Medama](https://oss.medama.io) server (for example `https://stats.example.com`), for cookieless analytics. The start page (for visitors who aren't signed in), `/privacy` and `/terms` load `<MEDAMA_URL>/script.js`, and the Medama origin is added to those pages' CSP `script-src` and `connect-src`. The app after sign-in, share links (`/p/…`, whose URLs carry tokens) and the sign-in pages never load it. The Privacy page switches its analytics line to match. Must be `https://` (`http://` only for localhost). Empty turns analytics off. |
| `ADMIN_EMAILS` | no | Comma-separated emails of server admins, who can use the admin API (`/api/admin/*`). Empty turns the admin API off (every route answers 404). |
| `SYNC_ALLOWED_EMAILS` | no | Comma-separated emails that get Pro Individual (sync and share links) without a subscription. Unset means every signed-in account, unless `REQUIRE_PLAN=true`. |
| `TEAM_ALLOWED_EMAILS` | no | Comma-separated emails that get Pro Team (team workspaces, 10 members) without a subscription. Unset means everyone, unless `REQUIRE_PLAN=true`. Invited members only need an account. |

Cloud sync needs no extra service: it uses the same database. The migration adds the `notes` and `note_history` tables on the next deploy. In the app, open the Account drawer and press **Turn on sync**; it offers to download a backup of this browser's notes before uploading them.

Workspaces and the MCP server need nothing extra either: migration `0003_workspaces.sql` runs on the next deploy. Invites are emailed when SMTP is set. The invited person signs in with the Google account for that address and accepts under Account.

**Live review counts (SSE).** Owners and editors keep one Server-Sent Events stream open at `/api/events`, so the sidebar's **AI review** count updates when an AI files a proposal or report, or someone decides one. Dokploy's Traefik streams responses by default, so there is nothing to set. If you add a compression or buffering middleware to this router, or another proxy (nginx) in front, make sure `/api/events` isn't buffered; the app sends `X-Accel-Buffering: no` and `Cache-Control: no-store`. The stream sends a heartbeat every 25 seconds and closes after 15 minutes (the browser reconnects and signs in again), so proxy idle timeouts of a minute or more are fine. The event hub lives in the app process: run **one replica**. Several replicas would need the events passed between them (Postgres `LISTEN/NOTIFY`), which isn't built; without it the counts still update on the next sync.

Payments are on hold: no payment integration is built yet. It will use an official payment gateway, chosen later (see `docs/planning/phase-1.md` M5).

Any SMTP provider works; the app only speaks plain SMTP. Put secrets in Dokploy's environment settings, never in the repo (`.env` files are git-ignored). Turn on GitHub secret scanning for the repository (Settings → Code security).

### Upgrading from a version with sign-in links

Older versions could also sign people in with a link sent by email. Those accounts open with the Google account that has the same address: the first Google sign-in links them, and notes and workspaces stay. An account whose address isn't a Google account can't sign in anymore (browsers that are signed in stay so until their session ends, at most 30 days). Before you upgrade, count the accounts that haven't used Google yet. This only reads:

```sql
BEGIN TRANSACTION READ ONLY;
SELECT count(*) AS accounts,
       count(*) FILTER (WHERE google_sub IS NULL) AS without_google,
       count(*) FILTER (WHERE google_sub IS NULL AND email ~ '@(gmail|googlemail)\.com$') AS without_google_gmail,
       count(*) FILTER (WHERE google_sub IS NULL AND email !~ '@(gmail|googlemail)\.com$') AS without_google_other,
       count(*) FILTER (WHERE google_sub IS NULL AND email !~ '@(gmail|googlemail)\.com$' AND (
           EXISTS (SELECT 1 FROM notes n WHERE n.user_id = u.id AND n.deleted_at IS NULL)
           OR EXISTS (SELECT 1 FROM workspace_members m WHERE m.user_id = u.id))) AS other_with_notes_or_workspace
FROM users u;
ROLLBACK;
```

`without_google_gmail` will be fine. `without_google_other` may be: company addresses are often Google accounts, and anyone can [make a Google account for an existing address](https://support.google.com/accounts/answer/27441).

## Plans (set by an admin)

Until payments exist, you grant plans from the server. The image has no shell, so run the binary in the app container (it already has `DATABASE_URL`). Find the container with `docker ps --filter name=<your Dokploy app name>`.

```sh
docker exec <container> /shazydoc plan grant --email someone@example.com --plan pro_team --period yearly
docker exec <container> /shazydoc plan grant --email someone@example.com --plan enterprise --period custom --until 2027-12-31 --note "invoice 12"
docker exec <container> /shazydoc plan list --email someone@example.com
docker exec <container> /shazydoc plan end --email someone@example.com
```

Plans: `pro_individual`, `pro_team`, `enterprise`. Periods: `monthly` (default), `yearly`, or `custom` with `--until YYYY-MM-DD`. The person must have signed in once. Granting the same plan again adds a period after the current one. When a plan ends the account is on Free again: its synced notes stay readable, editable and exportable, but it can't add notes past the Free quota, and its workspaces become read-only.

The Free plan includes cloud sync for up to 50 notes or 1 MB on 1 device (3 devices if the account is in a paid team workspace) and personal MCP with 1 token and 100 tool calls a day. Images in notes count apart from that: 10 MB of synced images on Free, 500 MB on paid plans, and 500 MB per workspace (`ImageBytes`, `MaxScopeImageBytes`). Paid plans get 20,000 notes, 200 MB and 3 devices with no daily MCP cap. The numbers are `FreeQuota` and `PaidQuota` in `internal/billing/billing.go`. The daily MCP count is stored in Postgres (`mcp_daily_calls`, migration 0009), so restarts and deploys don't reset it; it starts again at 00:00 UTC. Set `REQUIRE_PLAN=true` once you rely on this. Pro prices on the pricing page show "Price coming soon" until you set them in `PRICES` in `web/js/planui.js`.

## Admin API

Accounts listed in `ADMIN_EMAILS` can call these with their normal signed-in session (same origin; `POST` needs the `X-CSRF-Token` header set to `csrf_token` from `GET /api/me`). Everyone else gets 404. Responses never include note content. Every change is in `audit_log` with the admin as actor.

| Route | What it does |
|---|---|
| `GET /api/admin/summary` | Counts: users, users with synced notes, active devices, active plans, workspaces |
| `GET /api/admin/users?q=&syncing=true&offset=` | Accounts, last seen first, 50 a page: plan now, synced notes and bytes, last sync, devices, MCP tokens |
| `GET /api/admin/subscriptions?email=` | Plan records, like `plan list` |
| `POST /api/admin/plans/grant` | `{"email","plan","period","from","until","note"}`, like `plan grant` |
| `POST /api/admin/plans/end` | `{"email"}`, like `plan end` |
| `POST /api/admin/users/{id}/revoke-mcp-tokens` | Revokes all of the account's MCP tokens |
| `POST /api/admin/users/{id}/sign-out` | Ends all of the account's sessions and frees its devices |

## Database roles (least privilege)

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

## Backups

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
