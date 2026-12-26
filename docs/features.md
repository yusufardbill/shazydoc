# Features

How the main features work, with pointers to the code.

## Guide notes

Built-in guide notes (`web/js/guide.js`) show under the `#guide` tag and in Ctrl/⌘ K search. They are read-only, live only in memory and are never saved, synced or included in backups. Update them when a feature changes.

## Links between notes

Type `[[` to pick a note in the same space (personal or one workspace). The link is stored as `[Title](note:<id>)`, so renaming a note keeps it working; **Linked from** under a note lists notes that link to it. Exports and share pages show only the link text. Code: `web/js/links.js`.

## Templates

The template button next to **+** (or Ctrl/⌘ K, "Template") starts a note from one of 9 built-in templates (ADR, PRD, Gherkin feature, HLA, RFC, bug report, meeting notes, API contract, frontend integration), free on every plan. They live in `shared/templates/` (`index.json` plus one `.md` each; each entry has a `when` line in plain words that MCP agents match against what the user describes); the web bundle and the Go MCP servers read the same files, and a note made from one starts with `template: <id>` frontmatter.

The menu also has the **Spec before code** pack: 8 templates (`spec-*`, `"pack": "spec"` in `index.json`) for writing a project's spec in order before any code: spec state, discovery, recon, BRD, SRD, implementation plan, verification report and handoff. The spec state note tracks the current step; REQ IDs from the BRD carry into the SRD's SYS IDs, the plan and the verification. MCP agents get the same order in the server instructions. The pack's structure is adapted from [senior-fde](https://github.com/Harrypatria/senior-fde) by Harry Patria (MIT); see `shared/templates/NOTICE.md`.

## Starter docs

"Starter docs" in the template menu, in Ctrl/⌘ K and in an empty note list creates 4 linked example notes about a made-up project: AGENTS.md, architecture and schema, API contract, tasks and handoff. They are only made on request, never automatically. The texts are in `shared/starter/` (kept out of `shared/templates/`, so MCP doesn't list them); `web/js/starterfill.js` fills in ids and dates. For anyone but the workspace owner they start as `needs_review` without `ai_safe`, because the server refuses verified notes from others.

## Callouts and diffs

A quote that starts with `[!NOTE]`, `[!TIP]`, `[!IMPORTANT]`, `[!WARNING]` or `[!CAUTION]` on its own line shows as a callout, as on GitHub (top level only; a marker with no text after it stays a quote). A ```` ```diff ```` block colors added and removed lines. Both look the same in the editor, `.html` export, PDF and share pages. The rules are in `web/js/blocks.js`, the styles in `web/styles/blocks.css`, with a copy in `EXPORT_CSS` for standalone files.

## Images

Paste a screenshot or drop a picture into a note. The browser resizes it (longest side 1600 px, WebP), keeps it in IndexedDB and writes `![alt](img:<sha256>)` in the note. With sync on, the app uploads the pictures the server doesn't have after it pushes notes (`/api/sync/images/...`, migration `0010_images.sql`, Postgres `bytea`, 2 MB per image), and another device downloads one when it shows it. A picture no live note uses is deleted from the server an hour after its upload. Share pages show a note's pictures; HTML and PDF exports embed them; the ZIP backup has them under `images/`, the JSON backup and `.md` export don't. Code: `web/js/images.js`, `internal/notesync/images.go`.

## Version history

Version history (note menu → Version history) keeps an older version while you edit, at most one every 10 minutes per note and the newest 20 in this browser, plus versions that lost a sync conflict ("replaced by a newer edit") and ones replaced by an AI edit, including a proposal accepted in the review queue ("before AI edit"). When a sync puts a version in history, the app says so with a button that opens the versions.

In a workspace, when anyone but the owner empties a note or removes more than half of it, the server keeps the old text in the note's history ("before large edit") and the Activity log shows who did it, so the owner can restore it.

## Share links and account data

Pro users can share a synced note from the note menu (**Share link…**). The link `https://shazydoc.cloud/p/<slug>` shows a read-only page, hidden from search engines unless they turn that off, and stops working when they press **Stop sharing**, trash the note, or their plan ends. Workspace notes can be shared too: the owner picks **Who can share links** in the workspace's settings (owners only, the default, or owners and editors; viewers never). Shared pages leave out role-only blocks and the frontmatter. In a workspace only verified notes without a `roles` list can be shared; the link pauses while the note isn't verified (for example after an editor's change) and works again once the owner verifies it. A workspace link stops when its maker leaves the workspace or can no longer share there, when the note is trashed, or when the workspace's plan ends, and the owner can see and stop every link of the workspace. In the Account drawer, **Export account data** downloads everything the server stores for the account, and **Delete account** removes it for good.

## Workspaces for connected AI apps

An app that signed in to `/mcp` (OAuth) reaches the user's personal notes and each workspace the user turned on for it: off (the default), read only or propose only. The user sets it on the consent page and under **Manage access** in the Account drawer (`PATCH /api/mcp/tokens/{id}/access`), also after connecting.

- The levels are in `mcp_workspace_access` (migration `0017_mcp_workspaces.sql`). Role, lens and plan are read on every call. Leaving a workspace deletes its rows.
- `list_workspaces` names only the workspaces that are on. `list_docs`, `search` and `propose_new_doc` take a `workspace` id; tools with a note id find the workspace themselves.
- An app never writes in a workspace. New notes, edits and reports wait in the workspace's AI review.
- Pasted tokens don't change: personal ones stay personal, and `/mcp/feedback` and `/mcp/developer` stay bound to one workspace.

Code: `internal/mcp/spaces.go`. Design: `docs/superpowers/specs/2026-12-27-mcp-workspace-access-design.md`.

## Publish to your own site

Pro users can show their notes as articles on their own website: personal notes, and verified notes of a workspace they own (the same rule as public share links). They add a site under **Sites** in the Account drawer, put its token in the site's build, and pick **Publish to site…** in a note's menu. The site reads the articles while it builds and makes its own pages. The in-app guide (**Integration**, under `#guide`) has the endpoints, a ready script and the deploy hook setup.

- An article is a copy (`articles` table, migration `0016_sites.sql`), so an edit reaches the site only after **Publish update**. The app sends the SHA-256 of the note on screen, and the server refuses when its synced copy differs. No MCP tool or CLI command can publish.
- For the site: `GET /api/content/v1/articles`, `/articles/{slug}` and `/images/{id}`, with `Authorization: Bearer shz_site_…`. For the app: `/api/sites` and `/api/sites/{id}` with `/token`, `/deploy` and `/articles/{note_id}`.
- A trashed note's article is hidden; deleting the note forever deletes it. When the plan ends the API answers 403, so a build fails instead of dropping every article.
- A deploy hook gets a GitHub-style push body with the site's branch, which Dokploy checks.

Limits: 5 sites per account, 500 articles per site. Code: `internal/publish`, `internal/core/article.go`, `web/js/siteui.js`. Design: `docs/superpowers/specs/2026-12-26-publish-to-site-design.md`.

## Privacy and Terms pages

The Privacy Policy and Terms of Service are public pages at `/privacy` and `/terms` (`web/privacy.html`, `web/terms.html`), linked from the sidebar, the sign-in form and share pages. They describe the hosted service at shazydoc.cloud; if you run your own copy, edit them to match it. The contact line comes from `LEGAL_CONTACT_URL` (see [self-hosting](self-hosting.md)). Google's OAuth consent screen asks for both links. Update them when what the server stores changes.
