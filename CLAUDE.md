# CLAUDE.md

Shazydoc: local-first Markdown notes. Go (stdlib `net/http`; only dependency is `pgx` for PostgreSQL) embeds `web/`. The frontend is Vanilla JS ES modules, no framework, bundled by esbuild into `web/dist/` (not committed).

## Commands
- Build frontend: `npm run build` (required before `go run`/`go build`)
- Run: `go run ./cmd/shazydoc` (port from `PORT`, default 8080)
- Test: `npm test && go test ./...`
- Accounts locally: `docker compose up -d`, then run with `DATABASE_URL=postgres://shazydoc:shazydoc@localhost:5432/shazydoc?sslmode=disable`. Without `DATABASE_URL` the server runs in local mode (no accounts).
- Integration tests: `TEST_DATABASE_URL=postgres://shazydoc:shazydoc@localhost:5432/shazydoc_test?sslmode=disable go test ./...` (auth tests drop the test DB's public schema; sync, workspace and MCP tests use their own schemas).

## Rules
- **English only, always.** Shazydoc is a global product: all UI text (buttons, labels, placeholders, toasts, errors, empty states, landing copy), export output, config keys, file and identifier names, code comments, tests, commit messages and docs are in English. Dates and numbers follow the browser locale. This holds for all future work. (Chatting with the owner can stay in Indonesian.)
- The work plan is in `docs/planning/phase-1.md` (milestones M1–M6). Security: `docs/architecture/security-baseline.md`.
- Keep the CSP: no inline scripts, CDNs, or `unsafe-*` on the main page. Styles injected at runtime use the nonce (`CSP_NONCE` in `editor.js`). Mermaid runs only inside the `/mermaid-frame.html` iframe.
- Never use `innerHTML` for user text. Render Markdown through `exporter.js` (markdown-it `html:false` + DOMPurify).
- Change tag rules in `shared/test-vectors/tags.json` first; the JS parser (`web/js/parser.js`) and Go parser (`internal/core/tags.go`) must pass the same vectors.
- The 10-field note schema and the last-write-wins rule are in `docs/architecture/stack.md` §3. Losing versions go to the `history` store.
- Cloud sync (M3): the server decides every conflict (`internal/notesync`). Browser-side decisions are pure functions in `web/js/syncplan.js` (tested); `web/js/sync.js` only moves data. Every sync query is scoped to the signed-in user. Versions of a note never go down on any device.
- Workspaces (M4): every workspace query loads the caller's role from `workspace_members` in the same transaction (`internal/workspace`, `notesync.Scope`). Never trust a `workspace_id` or role from the client; non-members get 404. Sensitive changes call `audit.Log`; `audit_log` is append-only and never holds note content.
- The personal MCP (`/mcp`) reaches only the token owner's live personal notes. A `read` token only reads; a `write` token may also create notes and replace a note's content (`create_doc`, `update_doc`), and every such edit saves the replaced version to note history. No AI path may delete, trash or pin a note, change settings or verify a note. Workspace MCP (`/mcp/feedback`, `/mcp/developer`) and the CLI may only create review-queue items (`propose_update`, `flag_mismatch`); in workspaces only a human accepting in the review queue writes. All MCP output wraps note text in nonce delimiters; tokens are stored as hashes and bound to workspace, user, lens and scope.
- An app connected by OAuth also reaches the workspaces its user turned on for it (`mcp_workspace_access`, `internal/mcp/spaces.go`): off by default, read, or propose. It never writes in a workspace, and no MCP tool may create or change a workspace or its access.
- Publishing to a user's site (`internal/publish`): an article is a copy that changes only when the owner publishes in the app. No MCP tool, CLI command or token may publish or unpublish. When the plan ends the content API answers an error, never an empty list. A workspace note can be published only by the workspace's owner and only while it passes `core.NotPublic` (verified, every role), like share links. Deploy hooks go only through `hookClient` (public addresses, https, no redirects).
- Only the workspace owner can verify a note, turn on `ai_safe` or change `last_verified` (enforced in notesync). Role Lens logic lives in `internal/core/lens.go` and `web/js/lens.js`, kept in step by `shared/test-vectors/lens.json`.
- Payments are on hold until an official payment gateway is chosen; don't build payment flows.
- The server must always boot and serve local mode without `DATABASE_URL`.
- npm versions are pinned exactly. Don't add dependencies without a clear reason; the owner dislikes over-engineering.
