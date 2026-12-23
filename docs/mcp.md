# AI access (MCP)

## Personal MCP server

Shazydoc has a personal MCP server at `https://shazydoc.cloud/mcp` for your own synced personal notes (not workspace notes, not trash). You pick the access when you create a token:

- **Read-only:** `list_docs`, `get_doc` and `search`. It can't change anything. Tokens made before read & write existed stay read-only.
- **Read & write:** the same, plus `create_doc` (a new note from Markdown) and `update_doc` (replace a note's whole content). The version an edit replaces is saved to the note's history (shown as "before AI edit"), so you can restore it from the note's menu. No tool deletes, trashes or pins a note or changes a setting. Notes over 100 KB can't be edited this way.

Every MCP endpoint (personal, read & feedback and developer) also has `list_templates` and `get_template`, so an agent can write an ADR, PRD, Gherkin feature or other note in the same layout as the app's templates. For a project spec, the server instructions point agents to the Spec before code pack (`spec-*`): start with `spec-state`, write one note per step, and continue from the spec state note when one exists.

Migration `0006_mcp_write.sql` adds the new scope on the next deploy; there are no new environment variables.

This works on every plan; Free includes 1 personal token and 100 tool calls a day (only `tools/call` counts, reset at 00:00 UTC; Account, AI access shows today's count), and notes an AI creates count toward the sync quota.

1. Turn on sync, then open the Account drawer, **AI access**, pick *read-only* or *read & write*, and create a token. It is shown once; copy it then.
2. Add the server to your client. Claude Code:

   ```sh
   claude mcp add --transport http shazydoc https://shazydoc.cloud/mcp --header "Authorization: Bearer shz_mcp_..."
   ```

   Other clients that support remote Streamable HTTP servers with custom headers usually take JSON like:

   ```json
   { "mcpServers": { "shazydoc": { "url": "https://shazydoc.cloud/mcp", "headers": { "Authorization": "Bearer shz_mcp_..." } } } }
   ```

3. Custom connectors in claude.ai and the Claude apps sign in with OAuth, which Shazydoc doesn't offer yet, so use a client that accepts a header.

Tokens expire (7 to 365 days), can be rotated or revoked any time in the same drawer, and are deleted with the account. Note content in responses sits between `<<<BEGIN UNTRUSTED NOTE DATA …>>>` markers so the AI treats it as data, not instructions.

## Workspace AI

Migration `0005_phase2.sql` runs on the next deploy; there are no new server environment variables. Everything here needs a paid workspace plan (a `free` workspace is read-only and gets no AI access).

**Role Lens.** A note's frontmatter decides who sees it (`status`, `roles`, `ai_safe`, `last_verified`), and `<!-- role:backend-only -->` … `<!-- /role:backend-only -->` blocks are visible to that lens only. The filter hides when in doubt: misspelled markers still count, a name that isn't a role is hidden from every lens, a marker inside a line hides that line, an unclosed block hides the rest, and an opening marker counts inside fenced code too (use inline code to write about one). The owner sets each member's lens (e.g. `backend`, `frontend`, `marketing`) in Manage workspace. Viewers get only verified notes for their lens, filtered on the server; drafts never reach their browser. Only the workspace owner can mark a note verified, turn on `ai_safe` or change `last_verified`. When an editor changes a verified note (by hand or by accepting an AI proposal), the server sets it back to `needs_review` and keeps the verified version in history (migration 0008); viewers and AI feeds lose it until the owner verifies it again.

**AI Context Pack.** Export → *AI Context Pack…* builds a paste-ready `.md` for one lens, with an optional instruction header, freshness dates and a size/token estimate. If the secret scanner finds something that looks like a key, copy and download wait until you tick that you checked it.

**Workspace AI tokens.** In the Account drawer → AI access, pick the access:

| Access | Endpoint | What the AI can do |
| :--- | :--- | :--- |
| Personal (read, or read & write) | `/mcp` | Read your own personal notes; a read & write token can also create and edit them, with the old version kept in history. |
| Read & Feedback | `/mcp/feedback`, `/feed/<token>` | `list_docs`, `get_doc`, `search_context` over verified + `ai_safe` notes of your lens, and `flag_mismatch`. |
| Developer | `/mcp/developer`, CLI | `list_docs`, `get_doc`, `search`, `propose_update` (needs `base_version`) and `flag_mismatch`, over your lens. Owners and editors only. |

A token is bound to the workspace, you, your lens and its scope; a `role` or `lens` argument from the AI is ignored. Changing your role or lens, or leaving the workspace, revokes your workspace tokens. Up to 10 active tokens per account. Proposals are limited to 20 an hour per token, reports to 30, and a workspace queue holds at most 200 open items.

```sh
claude mcp add --transport http shazydoc-developer https://shazydoc.cloud/mcp/developer --header "Authorization: Bearer shz_mcp_..."
```

**Review queue.** Owners and editors of a workspace with an active plan see **AI review** in the sidebar while that workspace is open, with the number of open items; it updates live. Selecting it lists the open items in the note list (note title, kind, agent, time; **Show recently handled** adds the last decided ones), and selecting an item opens it in the editor pane, which shows each proposal as a diff (hidden Unicode such as zero-width and bidi characters is shown as `U+XXXX`) and each mismatch report, with Accept / Reject (or Resolved / Dismiss for a report) right there. Accepting writes the new version as you; if the note changed since the AI read it, the proposal is marked out of date instead. The AI never writes a note directly and can't verify one.

**Read-Only Feed.** A Read & Feedback token also gives a feed URL that returns the pack as `text/markdown` (`Cache-Control: no-store`, `X-Robots-Tag: noindex`). `Authorization: Bearer` on `/feed` is preferred; `/feed/<token>` is for tools that only take a URL. When the scanner finds something, the feed answers 423 until the token's owner checks it under *Feed check* and approves it. Reads are logged per token without content.

**CLI.** The same binary is the CLI:

```sh
export SHAZYDOC_URL=https://shazydoc.cloud SHAZYDOC_TOKEN=shz_mcp_...   # a Developer token
shazydoc pull --role backend          # writes ./shazydoc-docs/*.md; --role only checks the token's lens
shazydoc propose shazydoc-docs/checkout-api-01abcdef.md --message "New /v2 path"
shazydoc pack --out context.md        # verified + ai_safe only; --include-drafts, --no-header, --reviewed
```

The CLI only reads and writes inside the current folder (no `../`, no symlinks out of it), keeps local edits on the next pull unless `--force`, and sends the token only over HTTPS (plain HTTP for localhost).

Not built yet: GitHub one-way sync (P2.6).

