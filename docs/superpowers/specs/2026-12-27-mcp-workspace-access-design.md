# Workspace access for connected AI apps

Approved by the owner on 2026-12-27.

## Why

An app connected to `/mcp` by signing in (OAuth: claude.ai and others) reaches personal notes only. It doesn't know that workspaces exist, so the owner can't have an AI help in a workspace made for articles. Workspace tokens (`/mcp/developer`) exist, but they must be pasted, and they can't suggest a new note. Publishing to a site works for personal notes only.

## Goals

- One connection, with its own access level per workspace, changed in Shazydoc at any time without connecting again.
- The AI can list the workspaces it may use and what it may do in each.
- An AI can suggest a new note in a workspace.
- Workspace owners can publish a workspace's notes to their site.

## Not goals

- An AI writing directly in a workspace. It proposes; an owner or editor accepts (unchanged rule).
- Creating, renaming, deleting or configuring a workspace, or publishing, over MCP.
- Changing pasted tokens. They work as before.
- Workspaces on the Pro Individual plan.

## Approaches

| Approach | Trade-off |
|---|---|
| **Access per workspace on the connection (chosen)** | One server URL; each app has its own levels; needs a small table |
| A separate OAuth connection per workspace | No new table, but one connector per workspace, and the AI sees only one at a time |
| One setting per workspace for every app | Simple, but Claude and another app couldn't differ |

## Rules

- Levels per workspace: **Off** (the default, also for new workspaces), **Read only**, **Propose only**. Personal notes keep read only, propose only, or read & write, and can be changed too.
- The member's role, lens and the workspace's plan are read on every call. Viewers can give read only, and the app then sees what a Read & feedback token sees (verified and AI-safe, for their lens). For owners and editors the app sees every status through their lens, like a Developer token.
- Leaving or being removed from a workspace deletes its access rows.
- `list_workspaces` shows id, name, level and role of the workspaces that are on. For the ones that are off it only says how many there are.
- `list_docs`, `search` and `propose_new_doc` take an optional `workspace` id; without it they mean personal notes. Tools that take a note id find the workspace by themselves.
- `propose_update` in a workspace needs `base_version`, as on `/mcp/developer`.
- Accepting a proposed new note creates it in the workspace. A proposal can't be verified or AI-safe.
- Every change of access is in the audit log, also in the workspace's Activity.

## Publishing from a workspace

- Only the workspace's owner, while the workspace's plan is active.
- The note must be **verified** and not limited to some roles: the same rule as public share links (owner's decision of 2026-12-23).
- The article is a copy, so it stays up when the note later goes back to review. Trash hides it; deleting the note forever or the workspace deletes it.
