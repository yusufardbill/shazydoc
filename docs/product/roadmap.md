# Shazydoc — Product Requirements & Roadmap

**Document status:** Active (Phase 1 in progress)
**Domain:** `shazydoc.cloud`
**Infrastructure:** Self-managed VPS via Dokploy (single Docker image)
**Product model:** Open-core (free local-first + paid cloud workspace)

## 1. Product Summary

**Shazydoc** is a collaborative Markdown note platform across roles, built to bridge technical team members (Backend, Frontend) and non-technical ones (Marketing, Product) around one `.md` source of truth.

### Problems it solves
* Developers are comfortable in GitHub and repos, but non-technical teams (e.g. Marketing) struggle to get the latest information without Git friction.
* Documentation copied by hand into Google Docs or chat goes stale quickly.
* In Phase 2, every team member can use AI with aligned context (*Role Lens*) without disagreeing on facts or leaking internal notes.

## 2. Development Phases

### Phase 1 — Core App, UI, Pricing, RBAC & Security Baseline (no AI collaboration)
**Goal:** Build a calm, lightweight local-first Markdown note app, with account foundations, RBAC, a 4-tier pricing system, and a **Security Baseline** before release.
Delivered in milestones M1–M6, each deployable on its own (details in `docs/planning/phase-1.md`). **M1 = local-first MVP**, which ships to production first.
* **UI & Editor:** Collapsible 3-column layout, light/dark mode, Focus Mode, *App-as-a-Landing-Page*, **CodeMirror 6** editor (*live decoration* + *floating bubble toolbar*), and a **Mermaid** renderer that loads only when needed.
* **Base functionality:** Note CRUD, *Pinned*, *Trash*, automatic `#nested/tag` parser, Quick Switcher (`⌘K`), Export (`.md`, `.html`, PDF), Import `.md`, and Backup/Restore JSON/ZIP.
* **Local-first storage:** IndexedDB with a sync-ready schema + periodic backup reminders. Sync conflicts use *last-write-wins*; the losing version goes to history.
* **User & workspace RBAC:** Lightweight auth (Magic Link / Google OAuth), workspace member management, and roles (`Owner/Admin`, `Editor`, `Viewer`) for the **Pro Team** and **Enterprise** plans.
* **Pricing & billing:** 4 plans (Free, Pro Individual Contributor, Pro Team up to 10 users, Enterprise), paid per period through an official payment gateway (integration on hold, gateway chosen later), no sneaky auto-debit.
* **Personal MCP server (in M4):** A user's own AI tools can read their own cloud notes through `list_docs`, `get_doc` and `search`, with hashed, expiring personal tokens. Pulled forward from Phase 2 so the AI angle can be tried early; the Dual MCP and `propose_update` stay in Phase 2. Since Dec 2026 a personal token can also be read & write (`create_doc`, `update_doc`; the replaced version goes to note history, no deletes).
* **Phase 1 security gate:** Must pass XSS sanitization, strict CSP, server-side RBAC filtering, anti-IDOR, payment webhook verification, *rate limiting*, and audit logging as per `docs/architecture/security-baseline.md`.

### Phase 2 — AI Context Integration & Dual MCP
**Goal:** Turn on a cross-role context intelligence layer on top of the Phase 1 foundation.
* **Role Lens & YAML frontmatter:** Dynamic per-role filtering of `<!-- role:backend-only -->` blocks, `status: verified`, and `ai_safe: true`.
* **AI Context Pack Compiler:** One-click export of a ready-to-paste `.md` bundle (with *system header* & token estimate) for non-MCP AI tools (e.g. the Marketing team).
* **AI Review Queue:** A queue of AI-proposed drafts (`propose_update` and `flag_mismatch`) checked against `base_version` (*human-only verify*).
* **Dual MCP Server:** Separate **Read & Feedback MCP** (Marketing/Observer) from **Developer Two-Way MCP** (Backend/Frontend).
* **GitHub One-Way Sync & CLI Bridge:** One-way sync from repo/OpenAPI into a Markdown folder, plus a Go CLI (`pull`, `propose`, `pack`).
* **Phase 2 security gate:** Must pass *secret/PII scanning*, *indirect prompt injection* protection, hashed *scoped* MCP tokens, anti-path traversal, and anti-SSRF.

### Publish to your own site (Dec 2026)
Personal notes as articles on the user's own website, read over an API while the site builds (Pro plans). First site: shaziadev.id. Since 27 Dec 2026 also verified notes of a workspace the user owns. Later, if there's demand: a drop-in script for sites without a build step.

### Workspaces for connected AI apps (Dec 2026)
An app connected by signing in can use the workspaces its user turns on, read only or propose only, set per app and per workspace. Open question for later: whether Pro Individual gets a workspace of its own (they need Pro Team now).

## 3. User RBAC Matrix (Pro Team & Enterprise)

| Role | Phase 1 access (base app) | Phase 2 readiness (AI collaboration) |
| :--- | :--- | :--- |
| **Owner / Backend** *(e.g. Rozak)* | Read, write, delete, manage members & billing | Full access, **human-only verify**, Two-Way MCP |
| **Editor / Frontend** *(e.g. Kifli)* | Read, write, propose changes, manage tags | Draft preview, `propose_update`, `flag_mismatch`, Two-Way MCP |
| **Viewer / Marketing** *(e.g. Andi)* | Read-only, export `.md`/PDF | Only `verified` + `ai_safe`, Context Pack, Read & Feedback MCP |

The pairs above are examples. Permissions come from the role (Owner, Editor, Viewer); the lens (`backend`, `frontend`, `marketing`, or any name) is set per member by the owner and only decides which role blocks and notes they see. In the app, viewers see verified notes of their lens; anything compiled for an AI (Context Pack defaults, feed, Read & Feedback MCP) is also limited to `ai_safe`. Only the owner verifies.

## 4. Pricing & Monetization (4 Tiers)

| Tier | Audience & capacity | Main features | Price / method |
| :--- | :--- | :--- | :--- |
| **Free (Local-First)** | Everyone, local in the browser, with a small cloud taste | Unlimited notes in the browser, `#nested/tag`, local search, export `.md`/`.html`/PDF, backup/restore JSON/ZIP. With an account: cloud sync up to **50 notes or 1 MB on 1 device** plus **10 MB of synced images**, personal MCP with **1 token (read-only or read & write) and 100 tool calls a day** | **Rp0** forever |
| **Pro Individual Contributor** | **1 user** (no RBAC) | Cloud sync (20,000 notes, 200 MB, max. 3 devices, 500 MB of images), *public share link*, publishing to your own site, personal Phase 2 features (*AI Context Pack* & personal MCP without a daily cap) | Monthly / yearly *(to validate: ~Rp15k–20k/month or ~Rp120k–149k/year)* |
| **Pro Team** | **Up to 10 users** | Everything in Pro + shared workspace, **full RBAC** (`Owner`, `Editor`, `Viewer`), RBAC audit log, Phase 2 collaboration features | Team plan monthly / yearly *(price set during validation)* |
| **Enterprise** | **>10 users / special needs** | Custom quotas, priority support, *self-host* / SLA / custom integration options | **Chat with admin** |

Over a quota nothing is lost: synced notes stay readable, editable, deletable and exportable; only adding more waits for an upgrade. A Free account that is a member of a paid team workspace gets 3 devices. Quotas live in `internal/billing` (`FreeQuota`, `PaidQuota`).

**Templates (built Dec 2026):** a free Templates menu with 8 built-in templates (ADR, PRD, Gherkin, HLA, RFC, bug report, meeting notes, API contract) in `shared/templates/`, and `list_templates` and `get_template` on every MCP endpoint so AI agents write in the same layout. Dec 22: the Spec before code pack (8 `spec-*` templates, adapted from senior-fde, MIT). Dec 23: a ninth template, frontend integration, and a plain-words `when` line on each template so MCP agents pick the document from the user's story. User-made templates come later (they'd be the reason for a templates table).

*Marketing note:* Avoid "lifetime / pay once forever" promises so the self-managed VPS costs stay sustainable.
