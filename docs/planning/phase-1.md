# Shazydoc — Phase 1 Task Order (Milestones)

Phase 1 stays big (local app + accounts + sync + RBAC + pricing), but it's split into milestones that are **each deployable on their own**. Finish and test one whole milestone, deploy it, then move on.

General rules for every milestone:
- `npm test` and `go test ./...` are green, `npm audit` is clean.
- The Docker image builds from `Dockerfile` and its healthcheck is healthy.
- The security gates in `docs/architecture/security-baseline.md` that apply to the milestone pass.
- All product text, buttons, config and naming are in English (the product is global).

---

## M1 — Local-First MVP (first deploy to `shazydoc.cloud`)

Free, no account, all data in the browser. This is what goes to production first.

**App shell & server**
- [x] Go static server (stdlib `net/http`, no dependencies) that embeds `web/`, plus `/healthz` and a `shazydoc healthcheck` subcommand for Docker.
- [x] Security headers from Go: strict CSP `script-src 'self'`, per-response nonce for CodeMirror's `<style>`, HSTS, `nosniff`, `Referrer-Policy`, `Permissions-Policy`, `frame-ancestors 'none'`.
- [x] `tokens.css` Light (Alabaster) & Dark (Warm Charcoal). Fonts `Inter`, `Newsreader`, `JetBrains Mono` are **self-hosted** (`@fontsource-variable` packages), not Google Fonts.
- [x] Collapsible 3-column layout + Focus Mode (`Esc` to exit), light/dark switch without flashing.

**Editor**
- [x] CodeMirror 6 (`@codemirror/lang-markdown`) bundled by `esbuild` into `web/dist/`.
- [x] *Live decoration* (`#`, `**`, `_` and link marks hide when the line isn't active), 2px terracotta cursor, *floating bubble toolbar* (`B`, `I`, `</>`, Link, Tag). No permanent toolbar.
- [x] **Lazy-loaded Mermaid**: ```` ```mermaid ```` blocks render as diagrams in the editor, `.html` export and PDF. The Mermaid library (~5 MB) is **downloaded only when a note has a mermaid block**, self-hosted, `securityLevel: 'strict'`, rendered in a same-origin iframe with its own CSP, SVG sanitized with DOMPurify and shown as an `<img>` (scripts in the SVG can't run).

**Storage & data**
- [x] IndexedDB with the 10-field sync-ready schema (see `docs/architecture/stack.md` §3A) + a `history` store.
- [x] All Notes, Pinned, Trash, search, tag filter.
- [x] `#nested/tag` parser (ignores `#heading`, code blocks/inline code, hex colors, URL fragments). JS and Go are tested with the same vectors in `shared/test-vectors/tags.json`.
- [x] *Persistent storage* request, Export `.md`/`.html`/PDF (print), Import `.md`, Backup/Restore JSON & ZIP.
- [x] Restore uses the **last-write-wins** sync rule; losing versions go to `history` (same as the cloud rule later).

**Productivity & polish**
- [x] Quick Switcher `⌘K` / `Ctrl+K` (notes + tags).
- [x] Custom context menu (browser menu fallback: `Shift + right-click`) and empty state (`⌘N`; in browsers it's `Ctrl+Alt+N` because `Ctrl+N` belongs to the browser).
- [x] *App-as-a-Landing-Page*: typewriter animation for first-time visitors with no local notes.
- [x] Mobile `390×844` with a *bottom accessory bar* (`#`, `B`, `I`, `☐`, Tag).

**Deploy**
- [x] Multi-stage Dockerfile (Node build → Go build → distroless nonroot), `HEALTHCHECK`, port `8080`. JS and Go tests run inside the build.
- [x] CI on GitHub Actions: install, test, build and audit from a clean checkout.
- [ ] Deploy on Dokploy to `shazydoc.cloud` (HTTPS via Dokploy's Traefik).

---

## M2 — Accounts & Sessions

No sync yet. The goal is that users can sign in and manage their devices.

- [x] PostgreSQL + migrations: `users`, `sessions`, `magic_links`, `devices`.
- [x] Magic Link sign-in (256-bit token, hashed, single-use, expires in 15 minutes, rate limited per IP & email). Google OAuth (state + PKCE + `id_token` validation) can follow in this milestone too. *(Update: sign-in by email is gone; Google is the only way in. The `magic_links` table is still there but unused.)*
- [x] Session cookie `HttpOnly; Secure; SameSite=Lax`, session rotation on sign-in, CSRF on all mutations.
- [x] Max. 3 active devices; revoking a device invalidates its session on the server.
- [x] *Account* drawer in the UI. Local mode keeps working without signing in.
- [x] Router: stdlib `net/http` (Go 1.22+ patterns) is enough for this API. Move to Chi only if the middleware gets messy.

## M3 — Cloud Sync (Pro Individual)

- [x] `notes` and `note_history` tables in PostgreSQL (same columns as IndexedDB).
- [x] Pull endpoint (changes since a server-assigned cursor, `seq`) and push endpoint (with `base_version`).
- [x] Conflicts: **last-write-wins** (see `docs/architecture/stack.md` §3D). The losing version is saved to `note_history`, never silently dropped.
- [x] Delete = tombstone (`deleted_at`) so deletions sync too.
- [x] One-way migration from local IndexedDB to the cloud account on upgrade, with an automatic backup first.
- [x] Size quotas per note and in total, rate limits on sync endpoints.

How it works (code in `internal/notesync` and `web/js/sync.js`, `web/js/syncplan.js`):

- The server is the only conflict judge. A push whose `base_version` matches the server version fast-forwards. Otherwise the newer `updated_at` wins (then the higher version; a full tie keeps the server copy), the loser goes to `note_history`, and the new version is above both.
- Since Dec 23, 2026: a push marked `meta_only` (pinned or trashed, text untouched) never replaces the server's text. A result has `kept: true` when two texts met and one went to history, and the app shows a message for it. An editor's edit made on a copy that was still verified, after someone else's edit sent the note back to review, is stored as `needs_review` instead of being refused. Refused notes are marked "Not synced", and signing out tries once more, then asks before it drops unsent workspace changes. Accepting an AI proposal keeps the replaced text in history (`ai_edit`, migration 0012).
- Every write gets a new `seq` from one sequence. Writes per user are serialized with an advisory lock, so a pull with `cursor=N` never misses a change.
- Limits: 3 MB per note, 100 notes per push, and per account the plan's quota (`billing.QuotaOf`): Free 50 notes and 1 MiB, paid plans 20,000 notes and 200 MiB. Quotas only block growth, so editing or deleting always works. Pull/status/history 120 requests a minute per user, push 60. History keeps the newest 20 versions per note and doesn't count toward the quota.
- Entitlement: `notesync.Entitlement` returns the caller's quota. Since M5 it is the user's plan (`billing.Plans.QuotaFor`), with `SYNC_ALLOWED_EMAILS` as the fallback for Pro Individual. Every plan syncs; Free with a small quota.
- In the browser, "Turn on sync" in the Account drawer downloads a ZIP backup first, then links this browser's notes to the account (IndexedDB stores `sync` and `meta`, DB version 2) and uploads them. After that it syncs 2 seconds after an edit, every minute while the tab is visible, and when the browser comes back online.

## M4 — Workspaces & RBAC (Pro Team)

- [x] `workspaces`, `workspace_members`, `audit_log` tables (append-only, no note content).
- [x] RBAC middleware (`owner`, `editor`, `viewer`) on the server; UI guards are for display only.
- [x] Every query checks `(workspace_id, user_id, role)` on the server (anti-IDOR).
- [x] Tier limits on the server: Pro Individual rejects member invites, Pro Team allows max. 10 active members.
- [x] Invite/remove members, change roles, revoke sessions of removed members.

**Personal MCP server (read-only, pulled forward from Phase 2)**

Lets a user's own AI tools read their own cloud notes early. Strictly read-only: the Dual MCP, `propose_update` and the rest stay in Phase 2 (`docs/planning/phase-2.md`).

> Update (Dec 2026, product decision for Pro Individual): a personal token can now be **read-only** or **read & write**, chosen when it is created; existing tokens stay read-only. A read & write token adds `create_doc` and `update_doc` for the owner's own live personal notes. Every edit saves the replaced version to `note_history` (reason `ai_edit`). No tool deletes, trashes or pins a note or changes settings. Migration `0006_mcp_write.sql`. Workspace MCP and the review queue are unchanged.

- [x] Read-only tools only: `list_docs`, `get_doc`, `search` over the signed-in user's own cloud notes (never other users' or workspaces' notes, never tombstones). No tool writes, deletes or changes anything.
- [x] Personal tokens: scoped to `(user_id, scope=read)`, stored as a **hash**, shown once at creation, with an expiry and instant **Rotate / Revoke** in the Account drawer. Revoking a device or signing out everywhere doesn't need to revoke tokens, but deleting the account does.
- [x] Rate limited per token, with size limits on responses.
- [x] Output wraps note content in clear delimiters that separate tool instructions from document content (indirect prompt injection, `docs/architecture/security-baseline.md` §2).
- [x] Only for plans with cloud sync (same server-side entitlement check as M3).

How it works (code in `internal/workspace`, `internal/mcp`, `internal/audit`, `web/js/teamui.js`):

- Migration `0003_workspaces.sql` adds `workspaces` (with a `plan` field), `workspace_members` (exactly one owner), `workspace_invites`, `workspace_notes` and `workspace_note_history` (same LWW engine and `seq` as personal notes), `audit_log` and `mcp_tokens`.
- Workspace sync uses the same `/api/sync/*` endpoints with `?workspace=<id>`. The server loads the caller's role in the same transaction as every read and write: non-members get 404, viewers get 403 on push, only the owner can delete a workspace note forever. The client's `workspace_id` and role are never trusted.
- Images in notes (added Dec 2026): `![alt](img:<sha256>)`, resized in the browser to 1600 px WebP and kept in IndexedDB (`images` store). Sync uploads the ones the server lacks after a push (`POST /api/sync/images/check`, `PUT`/`GET /api/sync/images/<id>`, same `?workspace=` scopes and roles; viewers only get images in notes they can see). The server checks the hash and the file type, stores at most 2 MB per image in `images` / `workspace_images` (migration `0010_images.sql`) and deletes ones no live note uses an hour after upload. Quota: Free 10 MB, paid 500 MB, workspace 500 MB, apart from the note quota. Share pages load them from `/api/p/<slug>/images/<id>` (only images in the shared note).
- Links between notes (added Dec 2026): `[Title](note:<id>)`, made with the `[[` picker, with a Linked from list; same space only.
- Roles: owners invite, remove, change roles, rename and delete; editors edit notes; viewers read. The UI hides what a role can't do, but the server is the check.
- Plan limits come from `workspaces.plan`: `pro_individual` rejects invites and role changes, `pro_team` allows 10 members (pending invites count). A user can own up to 3 workspaces and belong to 20. Invites are emailed with the sign-in mailer and expire after 14 days; they are accepted from the Account drawer by the invited email.
- Removing a member: access is checked live on every request, so a removed member's next sync gets 404 and the browser deletes that workspace's cached notes. Their personal account and devices stay signed in.
- Who may create a workspace: since M5 the owner's plan (Pro Team or Enterprise), with `TEAM_ALLOWED_EMAILS` as the fallback; `plan` follows the owner's plan.
- `audit_log` records invite, accept, remove, leave, role change, rename, workspace delete, permanent note delete, device revoke and MCP token create/rotate/revoke. A trigger blocks `UPDATE` and `DELETE` on it. Owners see the workspace's entries under Activity.
- MCP: `POST /mcp`, Streamable HTTP without sessions or SSE, JSON-RPC (`initialize`, `ping`, `tools/list`, `tools/call`). Tokens look like `shz_mcp_…`, only their SHA-256 is stored, up to 5 active per user, expiry 7/30/90/365 days, 60 requests a minute per token. Plans with a daily cap (Free: 100 `tools/call` a day) count in `mcp_daily_calls` per UTC day; the token list returns `calls_today` and `calls_reset_at`. `get_doc` cuts a note at 100 KB, `search` returns up to 20 results. Responses are `Cache-Control: no-store`. Personal notes only, never workspace notes, trash or tombstones. Connecting a client is in `docs/mcp.md`.

## M5 — Pricing & Payments

> **Payment integration is on hold.** Don't build it yet. It will connect to an official payment gateway, chosen later. The earlier plan (dynamic QRIS from a static DANA QRIS confirmed by a notification listener) is dropped. Until then, an admin sets plans on the server (`shazydoc plan grant`).

- [x] Pricing page/modal with the 4 tiers (see `docs/product/roadmap.md` §4). Pro prices show "Price coming soon" until they are set in `PRICES` in `web/js/planui.js`.
- [x] Plan & entitlement plumbing: subscriptions per period drive `notesync.Entitlement`, workspace creation and `workspaces.plan` (the hooks exist since M3/M4).
- [ ] *(On hold)* Checkout and payment confirmation through the chosen official payment gateway, following `docs/architecture/security-baseline.md` §1D: verified gateway signature, amount checked against the server price, idempotent callbacks, activation from server state only.
- [ ] *(On hold)* The amount is matched against the plan price in the server database, never from the client. The same callback must not extend a subscription twice.
- [x] Per-period subscriptions (monthly/yearly), no auto-debit. When it ends, reading & export keep working (*graceful downgrade*).
- [x] Enterprise: a Chat with Admin button, no checkout.

How it works (code in `internal/billing`, `cmd/shazydoc/plan.go`, `web/js/planui.js`):

- Migration `0004_plans_shares.sql` adds `subscriptions` (user, plan, period `monthly`/`yearly`/`custom`, `starts_at`, `ends_at`, `source = 'admin'`, note, `canceled_at`) and `share_links`.
- A user's plan is their active subscription with the highest rank (`pro_individual` < `pro_team` < `enterprise`). Without one, the env allowlists decide as before: `SYNC_ALLOWED_EMAILS` gives Pro Individual, `TEAM_ALLOWED_EMAILS` gives Pro Team, and an empty list means everyone. With `REQUIRE_PLAN=true`, empty lists grant nothing, so only subscriptions count.
- Admin commands (no payment): `shazydoc plan grant --email … --plan pro_team --period yearly`, `plan end --email …`, `plan list --email …`. A new period of the same plan starts when the current one ends. Both write `plan.grant` / `plan.end` to `audit_log`.
- `workspaces.plan` follows the owner's plan: on grant/end and hourly, owned workspaces are set to the owner's plan, or `free` when it lapses. Pro Individual owners keep their workspace without invites.
- Graceful downgrade: when a plan ends, personal pull, status and history still work, push is refused, and the browser keeps new edits locally. A workspace on plan `free` is read-only for everyone. Export always works.
- `GET /api/billing/plan` returns the plan, its end date and features. Enterprise's "Chat with Admin" opens `ADMIN_CONTACT_URL` (`https://` or `mailto:`); without it the button is disabled.

## M6 — Share Links & Public Release Gate

- [x] *Public share link* `/p/<slug>` for Pro (sanitized render, no scripts, optional `noindex`, rate limited).
- [x] Every point of the **Phase 1 Security Gate** in `docs/architecture/security-baseline.md` passes (table below; payment callbacks wait for the gateway).
- [x] Encrypted PostgreSQL backups + restore test (`scripts/backup.sh`, `scripts/restore.sh`, `docs/self-hosting.md` "Backups").

How it works (code in `internal/share`, `internal/account`, `web/share.html`, `web/js/share.js`):

- Share links are for synced personal notes on a plan with Share (any Pro), and for workspace notes when the workspace's plan has Share. Slugs are 22 random URL-safe characters. One active link per note, up to 100 per user for personal notes and 100 per workspace. `noindex` is on by default (`X-Robots-Tag: noindex, nofollow`). Stop sharing revokes the link for good; sharing again makes a new slug.
- Workspace share links (migration 0007): the owner sets `share_role` (Owners only, the default, or Owners and editors; viewers never) with `PATCH /api/workspaces/{ws}`. `POST /api/shares` takes `workspace_id`; `GET /api/shares?workspace_id=` lists every active link for the owner and the caller's own for anyone else. The maker or the owner can change or stop a link. A member leaving, being removed or demoted, or the setting going back to owners only revokes the links they can no longer have; a trashed note or an ended workspace plan pauses the link. Since Dec 23, 2026 only verified notes without a `roles` list are public: creating a link for any other note answers 409, and an existing link pauses while its note doesn't qualify (`paused` in the list says why). The public JSON, for personal notes too, drops role-only blocks (`core.FilterLens` with no lens) and the frontmatter. Create, change and stop are in the workspace's audit log.
- `/p/<slug>` is a static page under the app's normal CSP (`script-src 'self'`). It fetches `/api/p/<slug>` without cookies and renders with markdown-it (`html: false`) plus DOMPurify, like exports. Mermaid blocks are drawn as in the editor (since Dec 23, 2026): the source shows first, then `/mermaid-frame.html` draws it and the result replaces it as an `<img>`. Trashed or deleted notes and owners whose plan ended get the same 404 as a wrong slug. 120 requests a minute per IP.
- Account data: `GET /api/account/export` downloads everything the server holds for the account as JSON. `DELETE /api/account` (type your email to confirm) deletes the account and its notes, devices, tokens, share links and owned workspaces; it refuses while you own a workspace that has other members. Both are in the Account drawer with the "not end-to-end encrypted" note.

Phase 1 Security Gate (`docs/architecture/security-baseline.md` §1), checked Dec 2026:

| Point | Status |
| :--- | :--- |
| A. Sanitized Markdown, previews, `/p/<slug>`, `.html` exports | Pass (markdown-it `html: false` + DOMPurify, tests in `exporter.test.js`) |
| A. Safe parsers, long input | Pass (frontmatter is split, not YAML-parsed, so no anchors; size and line caps, long-input tests in JS and Go) |
| A. CSP, nosniff, HSTS, Referrer-Policy | Pass (`internal/server`) |
| A. `/p/<slug>` can't run user content | Pass (no scripts in content, fetched without cookies, same CSP) |
| A. Supply chain | Fixed: `govulncheck` added to CI next to `npm audit`; lockfiles pinned, no CDNs |
| B. Magic link: 256-bit, single-use, 15 min, hashed, rate limited per IP and email | Pass (removed since: sign-in is Google only) |
| B. Google OAuth state, PKCE S256, `iss`/`aud`/`exp`/nonce | Pass |
| B. Cookies, session rotation, CSRF | Pass (new session on sign-in; roles are checked live on every request, so a role change needs no new session; Origin check + CSRF token on mutations) |
| B. Device revoke, member removal, role change take effect on the server | Pass |
| C. Drafts and role blocks stripped on the server | Not applicable in Phase 1 (no draft status or role blocks yet; Phase 2) |
| C. Anti-IDOR, workspace isolation | Pass |
| C. Pro Individual rejects invites, Pro Team max. 10 | Pass |
| C. Append-only audit log | Pass, now also enforced by permissions with `scripts/db-roles.sql` |
| D. Payment callback signature, amount, idempotency, server-state activation | Not applicable (payments on hold); plans come only from server-side records |
| D. Graceful downgrade | Fixed (M5) |
| D. Rate limits: sign-in, sync, export, `/p/<slug>`; note and workspace quotas | Pass/fixed (export and share limits added in M6). "Report abuse" is a link to the admin contact, not an endpoint |
| E. HTTPS | Pass (Traefik in front; HSTS) |
| E. Encrypted backups + restore test | Fixed (`scripts/backup.sh`, `scripts/restore.sh`) |
| E. Separate runtime and migration DB roles | Fixed (`MIGRATE_DATABASE_URL` + `scripts/db-roles.sql`) |
| E. No secrets in repo, secret scanning | Fixed: `.env` ignored, history checked; turn on GitHub secret scanning in the repo settings |
| E. CORS allowlist, no stack traces or SQL errors | Pass (no CORS headers, so cross-origin reads are blocked; errors are generic) |
| E. Non-E2E disclosure, shared-device warning, export, deletion | Fixed (M6) |

---
**Gate to Phase 2:** Once M1–M6 are stable on desktop/mobile, move on to the *Role Lens Filter*, *AI Context Pack Compiler*, *AI Review Queue*, and *Dual MCP Server*. The personal read-only MCP server already ships in M4.
