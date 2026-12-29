# Shazydoc — Technical Architecture & Data Schema

## 1. Tech Stack (Light & Fast)
* **Frontend (browser):** HTML + plain CSS variables + **Vanilla JS (ES modules)** (no React/TypeScript, to keep the footprint small).
* **Core editor:** **CodeMirror 6** (`@codemirror/lang-markdown` + *live decoration* + *floating bubble toolbar*), bundled with `esbuild`.
* **Render & export:** `markdown-it` (`html: false`) + DOMPurify, Mermaid loaded only when a note has a ```` ```mermaid ```` block, ZIP via `fflate`. All versions are pinned in `package-lock.json`; fonts are self-hosted.
* **Local storage (Phase 1):** IndexedDB (with a *persistent storage* API request).
* **Backend & CLI (single binary):** **Go** + **PostgreSQL** (for cloud sync, auth, RBAC, billing, and later MCP/CLI). The API uses stdlib `net/http` (Go 1.22+ patterns); the only Go dependency is `pgx` for PostgreSQL. Chi will be reconsidered only if the middleware gets messy.
* **Deployment:** One Docker image (distroless, nonroot) on a VPS via **Dokploy**, domain `shazydoc.cloud`.

## 2. Project Folder Structure
Items marked *(M3+)* don't exist yet.
```text
shazydoc/
├─ cmd/shazydoc/             # Entry point: server + healthcheck subcommand
├─ internal/
│  ├─ core/                  # Pure Go: tag parser (later YAML frontmatter, RBAC logic)
│  ├─ server/                # Static server, security headers, CSP nonce
│  ├─ auth/                  # Accounts: Google sign-in, sessions, devices, mailer (workspace invites)
│  ├─ db/                    # PostgreSQL pool & embedded SQL migrations
│  └─ api/                   # (M3+) REST handlers: notes sync, billing, RBAC
├─ web/                      # Static frontend, embedded into the binary
│  ├─ index.html             # App shell + landing page
│  ├─ mermaid-frame.html     # Mermaid render iframe (its own CSP)
│  ├─ styles/                # tokens.css, app.css
│  ├─ js/                    # app, account, db, editor, notes, parser, exporter, mermaid, ...
│  └─ dist/                  # esbuild output (not committed)
├─ scripts/build.mjs         # esbuild bundle + font copy
├─ shared/test-vectors/      # Shared test vectors: JS parser == Go parser
└─ docs/
```

## 3. Phase-2-Ready Data Schema

### A. `notes` table (IndexedDB & PostgreSQL)
Keeps 10 required fields so moving from local to cloud is smooth, with no big changes:
* `id` (client UUID)
* `workspace_id` (UUID, null in local mode)
* `title` (string)
* `snippet` (string, 2-line preview)
* `content_md` (text — *canonical Markdown* + optional YAML frontmatter)
* `is_pinned` (boolean)
* `is_trashed` (boolean)
* `updated_at` (ISO-8601 / server timestamp)
* `deleted_at` (timestamp, null unless *soft deleted*)
* `version` (integer, starts at `1`, must be sent as `base_version` on update)

IndexedDB also keeps `text_version`, the version whose text the note still has. It never leaves the browser (not in pushes, backups or exports); sync uses it to tell a pin or a move to Trash from an edit.

### B. YAML Frontmatter Contract (Phase 2 anchor)
The parser reads this structure from Phase 1 on (stored as-is inside `content_md`):
```yaml
---
id: api-checkout-v1
title: Contract API Checkout
owner: rozak
status: verified          # draft | needs_review | verified | deprecated
roles: [backend, frontend, marketing]
ai_safe: true
last_verified: 2026-12-20
---
```

### C. RBAC & Billing Tables (Phase 1 cloud)
* `users`: `id`, `email`, `name`, `created_at`
* `workspaces`: `id`, `name`, `owner_id`, `plan` (`free` | `pro_individual` | `pro_team` | `enterprise`)
* `workspace_members`: `workspace_id`, `user_id`, `role` (`owner` | `editor` | `viewer`)
* `devices`: `id`, `user_id`, `device_name`, `last_seen_at` (max. 3 active devices)
* `subscriptions`: `workspace_id`, `plan`, `billing_period` (`monthly` | `yearly`), `status`, `period_end`, `payment_provider` (the official payment gateway, chosen later; integration on hold)
* `orders`: `id`, `order_code`, `workspace_id`, `plan`, `billing_period`, `amount`, `currency`, `status` (`pending` | `paid` | `expired` | `cancelled`), `expires_at`, `paid_at`, `provider_ref` (unique, for callback idempotency). Final columns follow the chosen gateway; see `docs/planning/phase-1.md` M5.
* `audit_log`, `workspace_invites`, `workspace_notes`, `mcp_tokens`: added in M4, see `internal/db/migrations/0003_workspaces.sql`.

### D. Sync & Conflict Rule (Last-Write-Wins)
Used exactly the same way for local backup restore (M1) and cloud sync (M3):
1. The version with the newer `updated_at` wins.
2. If `updated_at` is equal, the higher `version` wins.
3. If still equal, the existing copy is kept.
4. The losing version is **saved to history** when its content differs, never silently dropped. Deletes are recorded as tombstones (`deleted_at`).
5. Cloud sync only: a change that didn't touch the text (pin, Trash) is pushed with `meta_only: true`, and the server keeps its own `title`, `snippet` and `content_md`. Its `updated_at` still decides whether the pin or Trash state applies.

`history` store (IndexedDB) / `note_history` table (PostgreSQL): `id`, `note_id`, `title`, `content_md`, `version`, `updated_at`, `saved_at`, `reason` (`conflict` | `restore` | `edit` in the browser only | `ai_edit` | `verified` | `large_edit`; the last two only for workspace notes).
