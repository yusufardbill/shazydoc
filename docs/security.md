# Security

How Shazydoc protects accounts and notes. To report a vulnerability, see [SECURITY.md](../SECURITY.md). The full baseline is in [architecture/security-baseline.md](architecture/security-baseline.md).

- CSP: `script-src 'self'`, no CDNs. Fonts are self-hosted. The one exception is optional analytics: with `MEDAMA_URL` set, the start page for signed-out visitors, `/privacy` and `/terms` also allow that one origin in `script-src` and `connect-src`. The Medama script sends the full page URL, so it is kept off share links and sign-in pages, whose URLs carry tokens.
- CodeMirror injects a `<style>`, so `index.html` is served with a random per-response nonce (the server replaces `__CSP_NONCE__`, `Cache-Control: no-store`).
- Mermaid (~5 MB) is downloaded only when a note has a ```` ```mermaid ```` block, rendered in the `/mermaid-frame.html` iframe with its own CSP and `securityLevel: 'strict'`, then shown as an `<img>`.
- Markdown is rendered by `markdown-it` with `html: false`, then DOMPurify.
- All npm versions are pinned exactly in `package.json` + `package-lock.json`.
- Accounts: sign-in tokens are 256-bit, stored only as SHA-256 hashes, single-use and valid for 15 minutes. Opening a link shows a confirm page; only the POST signs in, so email scanners that prefetch links don't burn them. Requests are rate limited per IP and per email, and the response is the same whether or not the email has an account.
- Session cookie `__Host-sd_session` (`HttpOnly; Secure; SameSite=Lax`), rotated on every sign-in. Every mutation checks the `Origin` header and a per-session CSRF token (`X-CSRF-Token`).
- At most 3 active devices per account. A 4th sign-in waits until a device is removed; removing a device revokes its session on the server immediately.
- Google sign-in uses state, PKCE (S256) and a nonce, and checks the `id_token` issuer, audience, expiry and `email_verified`.
- Workspaces: the server checks the caller's membership and role in the same transaction as every workspace read and write; the browser's workspace id and role are never trusted. Non-members get 404. Sensitive changes go to an append-only `audit_log` (database triggers block updates and deletes) without note content.
- Rendered Markdown (exports, share pages) keeps only the exact `class` values the renderer writes (callouts, diffs, role labels, tasks); a class that comes from note text is dropped. `web/js/sanitize.test.js` runs hostile HTML and Markdown through the real DOMPurify on `jsdom` (a dev dependency only).
- Share pages (`/p/<slug>`) use the same CSP, fetch the note without cookies and render it like exports; the server leaves out role-only blocks and the frontmatter, and shows a workspace note only while it is verified and not limited to some roles; `noindex` by default; 120 requests a minute per IP. The full Phase 1 security gate is in `docs/planning/phase-1.md` M6.
- Cloud mode is not end-to-end encrypted, and local mode keeps notes in the browser profile; the app says both in the Account drawer.
- MCP tokens are 256-bit, stored only as SHA-256 hashes, scoped (personal read, propose only or read & write, workspace Read & Feedback, or workspace Developer), rate limited per token (60/min) and per IP, and checked against the same entitlement and workspace membership on every call. Browser requests from other origins are refused.
- In workspaces, AI writes only ever create proposals in the review queue; a personal Propose only token works the same way with its owner's own review queue. A personal read & write token can edit only its owner's personal notes, and the replaced version goes to history. The owner-only verify lock is enforced in the sync code, so no client (AI or not) can verify around it.
