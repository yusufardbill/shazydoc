# AI access (MCP)

## Personal MCP server

Shazydoc has a personal MCP server at `https://shazydoc.cloud/mcp` for your own synced personal notes (not workspace notes, not trash). You pick the access when you create a token:

- **Read-only:** `list_docs`, `get_doc` and `search`. It can't change anything. Tokens made before read & write existed stay read-only.
- **Read & write:** the same, plus `create_doc` (a new note from Markdown) and `update_doc` (replace a note's whole content). The version an edit replaces is saved to the note's history (shown as "before AI edit"), so you can restore it from the note's menu. No tool deletes, trashes or pins a note or changes a setting. Notes over 100 KB can't be edited this way.
- **Propose only:** read like read-only, plus `propose_new_doc` (suggest a new note), `propose_update` (suggest a new version of a note) and `flag_mismatch` (report a note that looks wrong or out of date). Nothing changes until you accept. Proposals and reports wait under **AI review** in the sidebar, which shows for your personal notes once you have a Propose only token or open items; the count updates live. Accept applies the change (a replaced version goes to the note's history), Reject drops it, and a report is marked done with **Resolve**. If the note changed after the AI proposed an edit, Accept marks the proposal stale instead of overwriting your work. Limits: 200 open items per account, 20 proposals and 30 reports per token per hour. This scope is on every plan, Free included.

Search looks for each keyword on its own, in titles and text. Notes with every keyword come first, then notes with some of them; within that, title matches come first and the update time only breaks ties. It matches words as written (no synonyms), so short keywords work better than a sentence. Workspace search follows the same rules and only looks at text your role can see.

Every MCP endpoint (personal, read & feedback and developer) also has `list_templates` and `get_template`, so an agent can write an ADR, PRD, Gherkin feature or other note in the same layout as the app's templates. `list_templates` gives each template's "When" line, and the server instructions tell agents to pick the template from what the user describes (asking at most 3 short questions) and say which document they'll write, so users don't need to know the names. For a project spec, the server instructions point agents to the Spec before code pack (`spec-*`): start with `spec-state`, write one note per step, and continue from the spec state note when one exists.

Migrations `0006_mcp_write.sql` (write scope), `0013_mcp_oauth.sql` (OAuth sign-in), `0014_oauth_redirect_uris.sql` and `0015_mcp_propose.sql` (Propose only) run on deploy; there are no new environment variables. OAuth needs `PUBLIC_URL` set to the site's https address.

This works on every plan; Free includes 1 personal token and 100 tool calls a day (only `tools/call` counts, reset at 00:00 UTC; Account, AI access shows today's count), and notes an AI creates count toward the sync quota.

### Connect from claude.ai or a Claude app (custom connector)

Clients that sign in with OAuth only need the server URL; no token to paste.

1. Turn on sync in Shazydoc.
2. In claude.ai, open **Settings**, **Connectors**, **Add custom connector**, and enter `https://shazydoc.cloud/mcp` (no client ID or secret needed).
3. Select **Connect**. A Shazydoc page opens; sign in if asked (Google or an email link opened in the same browser).
4. Pick **Read-only**, **Propose only** or **Read & write** and select **Allow**.

The Gemini app works the same way: in gemini.google.com, open **Connectors**, add a custom MCP server with `https://shazydoc.cloud/mcp`, leave Client ID and Client secret empty, and select **Next**.

Claude Code signs in the same way: run `claude mcp add --transport http shazydoc https://shazydoc.cloud/mcp`, then `/mcp` and pick shazydoc to sign in.

The app then shows under Account, **AI access** as a connected app, with the same scopes, daily calls and limits as a token (on Free it uses the 1 personal token, so disconnect a pasted token first). **Disconnect** removes its access right away. Access tokens last an hour and the app renews them on its own; the connection ends after 90 days without use.

How it works, for other clients: Shazydoc is its own OAuth 2.1 authorization server. A request without a token gets `401` with `WWW-Authenticate: Bearer resource_metadata=".../.well-known/oauth-protected-resource/mcp"`. Authorization server metadata is at `/.well-known/oauth-authorization-server`. It supports the authorization code grant with PKCE (S256 only), refresh tokens, dynamic client registration at `/oauth/register` (up to 10 redirect URIs), and client ID metadata documents (an `https` URL as `client_id`). Redirect URIs must be `https` or a loopback address and match exactly. A public client's refresh token rotates on every use (a reused one ends the connection); a client with a secret keeps its refresh token, as Gemini expects. The consent form's answer goes back to the client through a page that moves on by itself instead of a redirect, because some clients' callbacks (Gemini's) redirect again to another origin, which a browser blocks after a form post. `state` can be up to 2,048 characters (the Gemini app sends about 1,100). Refused registrations, authorization requests and token requests are logged with the reason (never a secret or token), and each finished connection logs "oauth app connected" with the app's name. Every MCP session start logs `mcp initialize` with the client's name, and every tool call logs `mcp tool call` with the tool, the outcome (`ok`, `tool error` with its message, `invalid arguments` with the argument names, or `unknown tool`) and the time taken; note text is never logged. Scopes are `notes:read`, `notes:propose` and `notes:write`; the user can still choose less access on the consent page. Workspace endpoints only take pasted tokens.

### Connect with a pasted token

1. Turn on sync, then open the Account drawer, **AI access**, pick *read-only*, *propose only* or *read & write*, and create a token. It is shown once; copy it then.
2. Add the server to your client. Claude Code:

   ```sh
   claude mcp add --transport http shazydoc https://shazydoc.cloud/mcp --header "Authorization: Bearer shz_mcp_..."
   ```

   Cursor, in `~/.cursor/mcp.json` (or `.cursor/mcp.json` in a project; keep the token out of git):

   ```json
   {
     "mcpServers": {
       "shazydoc": {
         "url": "https://shazydoc.cloud/mcp",
         "headers": { "Authorization": "Bearer ${env:SHAZYDOC_TOKEN}" }
       }
     }
   }
   ```

   Codex, in `~/.codex/config.toml`, with the token in the `SHAZYDOC_TOKEN` environment variable:

   ```toml
   [mcp_servers.shazydoc]
   url = "https://shazydoc.cloud/mcp"
   bearer_token_env_var = "SHAZYDOC_TOKEN"
   ```

   Both can also sign in with OAuth instead of a token: in Cursor leave out `headers`; in Codex leave out `bearer_token_env_var` and run `codex mcp login shazydoc`. Other clients that support remote Streamable HTTP servers usually take the same `url` and `headers` JSON as Cursor.

Tokens expire (7 to 365 days), can be rotated or revoked any time in the same drawer, and are deleted with the account. Note content in responses sits between `<<<BEGIN UNTRUSTED NOTE DATA …>>>` markers so the AI treats it as data, not instructions.

### Prompts for AI agents

After you create a token, and any time under **AI access**, **Prompts for AI agents**, Shazydoc shows three prompts with a **Copy** button: **Document this project**, **Check code against the docs** and **Update docs after this session**. Paste one into your coding agent (Claude Code, Cursor, Codex or another); each names the `shazydoc` server and the tools to use, so it works the same in any client. They are also in the guide note "Guide: Prompts for AI agents". With a Propose only token, the agent's changes arrive under **AI review**.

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

