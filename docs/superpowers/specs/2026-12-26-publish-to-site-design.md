# Publish to your own site: design

Status: approved by the owner in conversation on 2026-12-26. This covers Shazydoc only; the `/artikel` pages on shaziadev.id are a separate piece of work.

## Why

The owner wants to write articles in Shazydoc and have them appear on shaziadev.id without touching that site's code. Later it can be sold to other site owners as a Pro feature.

## Goals

- Publish a personal note as an article on a site, with a slug, description, date and cover.
- The site reads published articles over an API while it builds, and serves them as its own HTML.
- Editing a published note never changes the article until the owner publishes again.
- Publishing starts a rebuild of the site.
- A guide in the app (`#guide`, Integration) that is enough to connect a site.

Not included: a drop-in script, iframes, workspace notes, comments, scheduled posts, payments. If workspace notes follow, only verified ones may be published (decision of 2026-12-23).

It fails if a half-finished or AI-written edit reaches the site without the owner publishing it, or if a site is rebuilt empty because Shazydoc answered with an empty list instead of an error.

## Approaches

| Approach | Trade-off |
|---|---|
| Iframe | Easiest to add, but the article doesn't count as the site's own content and never blends in. Shazydoc blocks framing today. |
| Drop-in script | One line on any site, but weaker SEO and no per-article link previews. |
| **API read at build time (picked)** | Full SEO, the site's own design, and pages stay up when Shazydoc is down. Articles appear once the build ends, and it needs a one-time setup. |

## Endpoints

For the site (header `Authorization: Bearer shz_site_…`, read-only, one site per token):

| Endpoint | Answer |
|---|---|
| `GET /api/content/v1/articles` | `{site, articles: [...]}`, newest first, without the text |
| `GET /api/content/v1/articles/{slug}` | one article with `content_md` and `images` |
| `GET /api/content/v1/images/{id}` | the bytes of a picture a published article uses |

For the app (session cookie plus CSRF, like the other account endpoints):

| Endpoint | Does |
|---|---|
| `GET /api/sites` | sites, their articles, `can_publish` and limits |
| `POST /api/sites` | add a site; the token is shown once |
| `PATCH /api/sites/{id}` | rename, or change the deploy hook |
| `DELETE /api/sites/{id}` | remove the site, its token and its articles |
| `POST /api/sites/{id}/token` | replace the token |
| `POST /api/sites/{id}/deploy` | start a rebuild now |
| `PUT /api/sites/{id}/articles/{note_id}` | publish, or publish an update |
| `DELETE /api/sites/{id}/articles/{note_id}` | unpublish |

## Rules

- An article is a copy taken at publish time (`articles`, migration `0016_sites.sql`).
- `PUT` carries the SHA-256 of the text the owner has open. If the synced note differs, the answer is 409 and nothing is published.
- The copy leaves out frontmatter, role-only blocks, HTML comments and lines that hold only tags (tags go in `tags`). Links to other notes become plain text. A leading `# Title` becomes `title` and leaves the text.
- A trashed note's article is hidden until the note is restored. Deleting the note forever deletes the article. Neither starts a rebuild.
- Pictures a published article uses are kept even when the note no longer uses them.
- When the plan ends, the content API answers 403, never an empty list.
- No MCP tool or CLI command can publish.
- Limits: 5 sites per account, 500 articles per site. Site tokens don't expire (a build that breaks on a date is worse) but can be replaced; only their hash is stored.
- No CORS headers: the token belongs in the build, not in a browser.

## Deploy hook

A `POST` with a GitHub-style push body, `{"ref":"refs/heads/<branch>"}`, and `X-GitHub-Event: push`. Dokploy compares that branch with the application's and answers 301 when it differs (`apps/dokploy/server/routes/deploy/refresh-token.ts`); hooks that ignore the body work too. Any answer outside 2xx is a failure.

The URL comes from the user, so requests go only to `https` on port 443, to public IP addresses (checked on the address actually dialed), without following redirects, with an 8 second limit. The answer's body is never shown. The app shows only the hook's host after saving.

The article is published even when the hook fails; the app says so and offers **Rebuild site**.
