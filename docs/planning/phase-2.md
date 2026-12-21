# Shazydoc — Phase 2 Tasks (AI Context & Dual MCP)

**Document status:** Built on branch `feat/phase2` (on top of M5/M6), except GitHub One-Way Sync. Notes under each slice say where the build differs from the plan.  
**Phase 2 focus:** Turn on the cross-*role* context intelligence layer (`Backend / Rozak`, `Frontend / Kifli`, `Marketing / Andi`) on top of the Phase 1 foundation, without reworking the database schema or the canonical `.md` format.

---

## Phase 2 Execution Map (Vertical Slices)

### P2.1 — Role Lens Compiler & YAML Frontmatter Filter
* [x] Turn on the parser & filter for `<!-- role:backend-only -->` and `<!-- /role:backend-only -->` blocks in the Go backend (`internal/core/`) and the *client preview* (`web/js/parser.js`), with a shared JSON *test vector*.
* [x] Implement dynamic filters by `status` (`verified` vs `draft` vs `needs_review` vs `deprecated`), `roles`, and the `ai_safe: true` flag.
* [x] **Zero-Trust Server Filtering:** Make sure the Go API strips internal blocks *before* the JSON is sent to a `viewer/marketing` browser (not hidden with CSS/JS).
* [x] Show a visual `last_verified` marker and an automatic *stale context* warning when a document hasn't been re-verified in a long time or its source code changed.

> Build note (P2.1): the stale warning covers "no `last_verified`", "older than 90 days" and "edited after it was last verified". Detecting source-code changes needs the GitHub sync, which isn't built. Lenses are free-form per-member names set by the owner; permissions still come from the role (owner/editor/viewer).

### P2.2 — AI Context Pack Compiler (For Non-MCP AI Tools)
* [x] Build the **Compile AI Context Pack** modal (reference: Stitch Screen 4) with lens target controls (`Backend`, `Frontend`, `Marketing`).
* [x] Add toggles: `Verified docs only`, `AI-Safe only`, `Include system header` (anti-hallucination instructions), and `Include freshness date`.
* [x] Estimate the bundle size (number of documents, characters, KB, and estimated tokens).
* [x] Provide **Copy Context Pack**, **Download `.md`**, and **Read-Only Feed URL** actions (the feed requires `Cache-Control: no-store` and `X-Robots-Tag: noindex` headers).

> Build note (P2.2): the Read-Only Feed URL comes with a Read & Feedback token (Account → AI access), not from the modal, because it needs a scoped, revocable token; the modal explains this.

### P2.3 — Automated Secret & PII Scanner (Security Gate)
* [x] Add an automatic pattern- and entropy-based scanner to the *Context Pack*, *Read-Only Feed URL*, and `propose_update` paths.
* [x] Detect likely leaks of API keys, JWT tokens, DB connection strings, or internal staging URLs outside `backend-only` blocks.
* [x] When something is detected, hold the export/publication until a human reviews and approves it.

> Build note (P2.3): the scanner (`internal/core/scan.go`, `web/js/scan.js`, shared vectors in `shared/test-vectors/scan.json`) holds the Context Pack until the user ticks that they checked it, holds the feed (HTTP 423) until the token owner approves the findings, and attaches findings to proposals so Accept needs an explicit acknowledgement.

### P2.4 — AI Review Queue & Diff Viewer (`base_version`)
* [x] Build the **AI Review Queue** UI (reference: Stitch Screen 3) to hold `propose_update` drafts and `flag_mismatch` reports.
* [x] Require a `base_version` check on every draft write (human or AI) to prevent *silent overwrites*.
* [x] Enforce **Human-Only Verify**: a hard server-side lock so requests with `author_type: ai-agent` are always rejected when they try to change `draft → verified`, turn on `ai_safe: true`, or delete permanently.
* [x] **Anti Indirect Prompt Injection in Diffs:** Show hidden Unicode characters (*zero-width* / *bidi override*) in the *diff* view so the human *reviewer* isn't fooled when pressing *Verify*.

> Build note (P2.4): `base_version` is required on every AI write (stale proposals are refused or marked out of date on Accept). Human edits keep the Phase 1 rule, last-write-wins with the losing version in history, as decided for M3. Human-only verify is stricter than planned: AI can't write notes at all, and among humans only the workspace owner can verify, turn on `ai_safe` or change `last_verified`. An edit by anyone but the owner to a verified note (including an AI proposal an editor accepts) sets it back to `needs_review`, with the verified version kept in history, until the owner verifies it again.

### P2.5 — Dual MCP Server (Read & Feedback vs Two-Way Developer)
> A **personal, read-only** MCP server (`list_docs`, `get_doc`, `search` over the user's own cloud notes) already ships early, in Phase 1 M4 (`docs/planning/phase-1.md`). P2.5 extends it to workspaces and roles: the role-filtered Read & Feedback MCP, the Developer Two-Way MCP with `propose_update`, `flag_mismatch`, and role-scoped tokens. Everything that writes to workspaces stays in Phase 2 and goes through the review queue. (A personal token can since be read & write for the owner's own notes; see the update note in `docs/planning/phase-1.md`.)

* [x] Strictly separate two MCP endpoints/servers:
  * **Read & Feedback MCP** (Marketing / Observer): exposes only `list_docs`, `get_doc`, `search_context`, and `flag_mismatch`. Automatically locked to `verified_only + ai_safe`.
  * **Developer Two-Way MCP** (Backend / Frontend): exposes `get_doc`, `propose_update` (requires `base_version`), and `flag_mismatch`.
* [x] Implement **Scoped Role Tokens**: bound to `(workspace_id, user_id, role, scope)`, stored as a **hash** in the DB, shown once at creation, with an expiry and instant **Rotate / Revoke** buttons.
* [x] **Anti Role Override:** The server must ignore any `role` argument sent by the AI client and always force the filter for the role embedded in the token.
* [x] Add per-token *rate limits* for `propose_update` and `flag_mismatch` so the review queue doesn't get flooded.

> Build note (P2.5): the Developer MCP also exposes `list_docs` and `search`, because an agent can't use `get_doc` without finding the document first. Developer tokens are for owners and editors only. Rate limits: 20 proposals and 30 reports per token per hour, at most 200 open items per workspace queue.

### P2.6 — Go CLI Bridge & GitHub One-Way Sync
* [x] Build local Go CLI commands (`pull --role <role>`, `propose <file.md> --base <ver>`, `pack --role <role>`).
* [x] **Anti Path Traversal:** Lock local CLI & MCP reads/writes to the allowed workspace directory only (reject `../` and *symlinks* outside the project folder).
* [ ] Implement **GitHub One-Way Sync** (repo/OpenAPI → Markdown folder) using a least-privilege GitHub App (`Contents: Read-only`), `X-Hub-Signature-256` signature verification, and anti-SSRF protection.

> Build note (P2.6): the CLI is the same binary (`shazydoc pull|propose|pack`, see `docs/mcp.md`). MCP never touches the file system, so the path guard applies to the CLI only. GitHub One-Way Sync is deferred.

---

## Definition of Done (Phase 2)
* [x] One canonical `.md` file (`Contract API Checkout`) can be compiled into different context slices for **Rozak (Backend)**, **Kifli (Frontend)**, and **Andi (Marketing)** with no internal block leaks.
* [x] **Andi** can copy an *AI Context Pack* or use the *Read & Feedback MCP* with a guarantee that only `verified` + `ai_safe` content gets in.
* [x] **Rozak/Kifli**'s coding agents can send `propose_update` through MCP/CLI with `base_version`, but **fail** when they try to *self-verify*.
* [ ] Every point of the **Phase 2 Security Gate** in `docs/architecture/security-baseline.md` passes.
  * Everything except the GitHub parts (webhook signatures, read-only GitHub App, anti-SSRF), which wait for the GitHub sync.
