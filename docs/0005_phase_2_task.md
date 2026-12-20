# Shazydoc — Phase 2 Tasks (AI Context & Dual MCP)

**Document status:** Ready to execute (after Phase 1 and the Phase 1 Security Gate pass)  
**Phase 2 focus:** Turn on the cross-*role* context intelligence layer (`Backend / Rozak`, `Frontend / Kifli`, `Marketing / Andi`) on top of the Phase 1 foundation, without reworking the database schema or the canonical `.md` format.

---

## Phase 2 Execution Map (Vertical Slices)

### P2.1 — Role Lens Compiler & YAML Frontmatter Filter
* [ ] Turn on the parser & filter for `<!-- role:backend-only -->` and `<!-- /role:backend-only -->` blocks in the Go backend (`internal/core/`) and the *client preview* (`web/js/parser.js`), with a shared JSON *test vector*.
* [ ] Implement dynamic filters by `status` (`verified` vs `draft` vs `needs_review` vs `deprecated`), `roles`, and the `ai_safe: true` flag.
* [ ] **Zero-Trust Server Filtering:** Make sure the Go API strips internal blocks *before* the JSON is sent to a `viewer/marketing` browser (not hidden with CSS/JS).
* [ ] Show a visual `last_verified` marker and an automatic *stale context* warning when a document hasn't been re-verified in a long time or its source code changed.

### P2.2 — AI Context Pack Compiler (For Non-MCP AI Tools)
* [ ] Build the **Compile AI Context Pack** modal (reference: Stitch Screen 4) with lens target controls (`Backend`, `Frontend`, `Marketing`).
* [ ] Add toggles: `Verified docs only`, `AI-Safe only`, `Include system header` (anti-hallucination instructions), and `Include freshness date`.
* [ ] Estimate the bundle size (number of documents, characters, KB, and estimated tokens).
* [ ] Provide **Copy Context Pack**, **Download `.md`**, and **Read-Only Feed URL** actions (the feed requires `Cache-Control: no-store` and `X-Robots-Tag: noindex` headers).

### P2.3 — Automated Secret & PII Scanner (Security Gate)
* [ ] Add an automatic pattern- and entropy-based scanner to the *Context Pack*, *Read-Only Feed URL*, and `propose_update` paths.
* [ ] Detect likely leaks of API keys, JWT tokens, DB connection strings, or internal staging URLs outside `backend-only` blocks.
* [ ] When something is detected, hold the export/publication until a human reviews and approves it.

### P2.4 — AI Review Queue & Diff Viewer (`base_version`)
* [ ] Build the **AI Review Queue** UI (reference: Stitch Screen 3) to hold `propose_update` drafts and `flag_mismatch` reports.
* [ ] Require a `base_version` check on every draft write (human or AI) to prevent *silent overwrites*.
* [ ] Enforce **Human-Only Verify**: a hard server-side lock so requests with `author_type: ai-agent` are always rejected when they try to change `draft → verified`, turn on `ai_safe: true`, or delete permanently.
* [ ] **Anti Indirect Prompt Injection in Diffs:** Show hidden Unicode characters (*zero-width* / *bidi override*) in the *diff* view so the human *reviewer* isn't fooled when pressing *Verify*.

### P2.5 — Dual MCP Server (Read & Feedback vs Two-Way Developer)
> A **personal, read-only** MCP server (`list_docs`, `get_doc`, `search` over the user's own cloud notes) already ships early, in Phase 1 M4 (`docs/0004_phase_1_task.md`). P2.5 extends it to workspaces and roles: the role-filtered Read & Feedback MCP, the Developer Two-Way MCP with `propose_update`, `flag_mismatch`, and role-scoped tokens. Everything that writes stays in Phase 2.

* [ ] Strictly separate two MCP endpoints/servers:
  * **Read & Feedback MCP** (Marketing / Observer): exposes only `list_docs`, `get_doc`, `search_context`, and `flag_mismatch`. Automatically locked to `verified_only + ai_safe`.
  * **Developer Two-Way MCP** (Backend / Frontend): exposes `get_doc`, `propose_update` (requires `base_version`), and `flag_mismatch`.
* [ ] Implement **Scoped Role Tokens**: bound to `(workspace_id, user_id, role, scope)`, stored as a **hash** in the DB, shown once at creation, with an expiry and instant **Rotate / Revoke** buttons.
* [ ] **Anti Role Override:** The server must ignore any `role` argument sent by the AI client and always force the filter for the role embedded in the token.
* [ ] Add per-token *rate limits* for `propose_update` and `flag_mismatch` so the review queue doesn't get flooded.

### P2.6 — Go CLI Bridge & GitHub One-Way Sync
* [ ] Build local Go CLI commands (`pull --role <role>`, `propose <file.md> --base <ver>`, `pack --role <role>`).
* [ ] **Anti Path Traversal:** Lock local CLI & MCP reads/writes to the allowed workspace directory only (reject `../` and *symlinks* outside the project folder).
* [ ] Implement **GitHub One-Way Sync** (repo/OpenAPI → Markdown folder) using a least-privilege GitHub App (`Contents: Read-only`), `X-Hub-Signature-256` signature verification, and anti-SSRF protection.

---

## Definition of Done (Phase 2)
* [ ] One canonical `.md` file (`Contract API Checkout`) can be compiled into different context slices for **Rozak (Backend)**, **Kifli (Frontend)**, and **Andi (Marketing)** with no internal block leaks.
* [ ] **Andi** can copy an *AI Context Pack* or use the *Read & Feedback MCP* with a guarantee that only `verified` + `ai_safe` content gets in.
* [ ] **Rozak/Kifli**'s coding agents can send `propose_update` through MCP/CLI with `base_version`, but **fail** when they try to *self-verify*.
* [ ] Every point of the **Phase 2 Security Gate** in `docs/0006_security_base_line.md` passes.
