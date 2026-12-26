# Workspace access for connected AI apps: plan

**Spec:** `docs/superpowers/specs/2026-12-27-mcp-workspace-access-design.md`

**Architecture:** a table `mcp_workspace_access (token_id, workspace_id, access)` hangs off the OAuth grant's `mcp_tokens` row. `/mcp` loads the caller's memberships with it and routes tools that name a workspace, or a note found in one, to the existing `aidocs` store.

- [x] 1. Migration `0017_mcp_workspaces.sql`: the access table, `oauth_codes.workspaces`, workspace `create` proposals, `articles.workspace_id`.
- [x] 2. `internal/aidocs`: `ProposeNew`, new notes in `Queue` and `Decide`.
- [x] 3. `internal/mcp/spaces.go`: memberships, tools with `workspace`, routing, `PATCH /api/mcp/tokens/{id}/access`. Test: `spaces_test.go`.
- [x] 4. Consent page: a level per workspace, kept with the code and applied on exchange.
- [x] 5. `internal/publish`, `internal/notesync`: articles from workspace notes. Test: `workspace_test.go`.
- [x] 6. App: Manage access in the Account drawer, Publish to site for workspace notes.
- [x] 7. Guide, docs, privacy page, `CLAUDE.md`.
- [x] 8. Full test run, browser check, local mode boot.

**Review focus:** a removed member's app; a viewer asking for propose; an app without access naming a workspace id; a note id that exists in two places; an ended workspace plan.
