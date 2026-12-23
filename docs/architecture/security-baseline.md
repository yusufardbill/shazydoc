# Shazydoc — Security Baseline & DoD Checklist

**Document status:** Active (must pass before release)
**Applies to:** Frontend (Vanilla JS + CodeMirror 6), Backend (Go + PostgreSQL), CLI, and the Dual MCP Server.

This document is the required reference for *coding agents* and human *reviewers*. Because **Auth, RBAC, and Pricing** moved into **Phase 1**, every security control in Section 1 must be done **before Phase 1's public release** (milestone M6). M1 (the local-first MVP) only needs to pass Section 1A, since it has no accounts or payments yet.

---

## 1. Phase 1 Security — UI, Base Functionality, RBAC & Pricing

### A. Frontend, Markdown Rendering & Browser Hardening
* **Strict Anti-XSS:** All rendered Markdown, note previews, YAML frontmatter metadata, *Public Share Links* (`/p/<slug>`), and *`.html` exports* must be sanitized with a strict *allowlist*. Block `<script>`, inline event handlers (`onclick`, `onerror`, etc.), and dangerous `javascript:` and `data:` URI schemes. Never insert user strings straight into the raw DOM (`innerHTML`); use *text nodes* or a vetted sanitizer.
* **Safe Parsers & Anti-ReDoS:** The YAML frontmatter, `#nested/tag`, and `<!-- role:... -->` block parsers (in JS and Go) must run in safe mode with no custom type execution, limit input depth/size, and be tested against *YAML anchor bombs* and extremely long input.
* **Security Headers & CSP:** Send these headers from the production server:
  * A strict `Content-Security-Policy`: `script-src 'self'` with no `unsafe-inline`/`unsafe-eval`. CodeMirror injects a `<style>`, so `style-src` uses a random per-response nonce (not `unsafe-inline`). Mermaid renders in the same-origin iframe `/mermaid-frame.html`, which has its own CSP (the only place with `style-src 'unsafe-inline'`, still no inline scripts), `securityLevel: 'strict'`, and the SVG is sanitized and then shown as an `<img>`.
  * `X-Content-Type-Options: nosniff`
  * `Strict-Transport-Security` (HSTS)
  * `Referrer-Policy: no-referrer` or `strict-origin-when-cross-origin`
  * The public `/p/<slug>` page must not run user content that could steal a signed-in user's session cookie.
* **Supply Chain:** Pin *CodeMirror 6* package versions and Go dependencies (`go.sum`, lockfile), run vulnerability audits in CI, and avoid third-party CDNs without integrity checks (SRI).

### B. Authentication, Sessions & Device Limits
* **Magic Link & Google OAuth:**
  * Magic Link tokens must be cryptographically random (at least 256-bit), *single-use*, expire in 10–15 minutes, and be **stored as a hash** in the database. Rate limit per IP and per email to prevent *email bombing* and *account enumeration*.
  * Google OAuth must validate the `state` parameter, PKCE, and the `id_token` claims (`iss`, `aud`, `exp`).
* **Session Cookies & CSRF:** Use `HttpOnly`, `Secure`, `SameSite=Lax` (at minimum) cookies. Rotate the session ID on sign-in and when the role changes. Apply CSRF protection to every mutating endpoint (`POST`, `PUT`, `PATCH`, `DELETE`).
* **Device Revocation:** When a user revokes a device (max. 3 active devices), removes a member, or changes a role, that device's session/token must be invalidated on the server immediately, not just deleted from the client browser.

### C. Server-Side Authorization & RBAC (Zero Trust Toward the Client)
* **Mandatory Server-Side Filtering:** `draft` notes and restricted blocks like `<!-- role:backend-only -->` **must not** be sent by the Go API to a `viewer/marketing` browser and then hidden with CSS/JS. Stripping must happen on the server before the JSON is sent. The block parser fails closed: a malformed or misplaced marker hides text, it never shows it (rules in `shared/test-vectors/lens.json`).
* **Anti-IDOR & Workspace Isolation:** Every PostgreSQL query must check the `(workspace_id, user_id, role)` combination on the server for note CRUD, search, tags, export, and billing. Never trust a `workspace_id` or `role` sent by the client.
* **Server-Side Pricing Tiers:** For the **Pro Individual Contributor** plan (1 user, no RBAC), the server must reject member-invite / role-change endpoints. For **Pro Team**, the server must cap active members at **10**.
* **RBAC Audit Log:** Record sensitive changes (invite/remove member, change role, change public/private visibility, permanent delete, revoke device) in an *append-only* log table without storing note content.

### D. Pricing, Payment Webhooks & Anti-Abuse
* **Payment Gateway Callback** (integration on hold; it will use an official payment gateway chosen later):
  * Every callback/webhook must be verified with the gateway's own signature scheme (*constant-time* comparison, timestamp/replay window where the gateway provides one), or confirmed by querying the gateway's API from the server.
  * The amount & currency must be matched against the plan price in the server database (ignore any price from the client).
  * An **idempotency key** (the gateway's event or transaction id, unique in the database) is required so repeated callbacks can't extend a subscription twice.
* **Server-State Activation:** A subscription becomes active only from a payment the backend verified, never from the browser's success *redirect* page. When a subscription ends, read & export keep working (*graceful downgrade*).
* **Rate Limiting & Payload Quotas:** Rate limit per IP and per account on the sign-in, sync, export, *report abuse*, and `/p/<slug>` endpoints. Cap the maximum size per note and the total workspace quota.

### E. Infrastructure, Backups & Privacy
* **Encrypted Backups & Least Privilege:** HTTPS on every path, encrypt PostgreSQL backup archives before storing them off the VPS, test *restores* regularly, and keep the application's runtime DB account separate from the migration/admin account.
* **Secret Management & Error Hygiene:** No `.env` files or credentials in the repo (enable *secret scanning*). Use a specific CORS *allowlist* and hide *stack traces* / SQL errors in production responses.
* **Honest Privacy & Data Rights:** State clearly that Cloud mode is **not E2E encrypted**, and warn about the risk of shared devices (*shared browser*) in local mode. Provide full data export and permanent account deletion.

---

## 2. Phase 2 Security — AI Context, Role Lens Compiler, Dual MCP & Git Bridge

* **Automated Secret & PII Scanner before `ai_safe`:** Add an automatic pattern- and entropy-based scanner to the *Context Pack*, *Read-Only Feed URL*, and `propose_update` paths. If it finds an API key, JWT token, DB connection string, or internal staging URL, hold the process until a human reviews it.
* **Defense Against *Indirect Prompt Injection*:**
  * Wrap MCP and *Context Pack* output in clear delimiters that separate system instructions from document content.
  * Strip foreign HTML comments during compilation (allow only the official role block markers).
  * In the *AI Review Queue*, show hidden Unicode characters (*zero-width* or *bidi override*) in the *diff* view so humans aren't fooled when pressing *Verify*.
* **Scoped Role Tokens & Dual MCP:**
  * MCP, CLI, and *Feed URL* tokens must be bound to `(workspace_id, user_id, role, scope)`, stored as a **hash**, shown once at creation, have an expiry, and come with instant **Rotate / Revoke** buttons.
  * The server must ignore any `role` argument from the AI client and always force the filter for the role embedded in the token.
  * Hard server-side lock: requests with `author_type: ai-agent` are automatically rejected when they try to change status `draft → verified`, turn on `ai_safe: true`, or delete permanently. Rate limit `propose_update` and `flag_mismatch` per token.
* **Anti Path Traversal & Anti-SSRF:**
  * The local CLI & MCP must lock file operations to the allowed workspace directory only (reject `../` and *symlinks* outside the project folder).
  * *GitHub One-Way Sync* must verify `X-Hub-Signature-256`, use minimal permissions (`Contents: Read-only`), and block outbound network access to local IPs/internal metadata.
* ***Read-Only Context Feed URL* Security:** Send `Cache-Control: no-store` and `X-Robots-Tag: noindex` headers, log access per token without storing document content, and prefer the `Authorization: Bearer` header.

> Build status (branch `feat/phase2`): everything in this section is in place except the GitHub One-Way Sync items, which wait for that feature. Two clarifications: AI clients never write notes, they only add review-queue items, so the `author_type: ai-agent` lock is enforced by having no AI write path at all, plus an owner-only lock on verify, `ai_safe` and `last_verified` for every client. The path-traversal rule applies to the CLI; the MCP servers don't touch files.

---

## 3. Security Gate Checklist (Must Pass Before Release)

| Area | Phase 1 Required Gate | Phase 2 Required Gate |
| :--- | :--- | :--- |
| **Input & Web** | Markdown/HTML sanitizing, strict CSP, *safe* YAML/regex parsers | Foreign HTML comment stripping & hidden Unicode detection in *diffs* |
| **Auth & Access** | Hashed auth tokens, CSRF, *device revoke*, server-side RBAC & block filtering, 1 vs 10 user limit, anti-IDOR | Hashed *scoped* MCP/CLI tokens + rotation, AI can't override the `role` parameter |
| **Billing & Abuse** | Payment callback signature + amount + idempotency checks, *rate limits* | `propose_update`/`flag_mismatch` *rate limits*, *Feed URL* quotas, `no-store` |
| **Data & Secrets** | HTTPS, encrypted DB backups + *restore* tests, repo *secret scanning*, account deletion | *Automated secret/PII scanner* before `ai_safe`/Context Pack/MCP |
| **Integration & Audit** | *Append-only* RBAC audit log, *error hygiene*, non-E2E disclosure | Anti path traversal (local CLI/MCP), webhook signatures & *read-only* GitHub App, anti-SSRF |
