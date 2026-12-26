# Publish to your own site: implementation plan

**Goal:** Publish personal notes as articles that a site reads over an API while it builds.

**Architecture:** A new package `internal/publish` holds the owner endpoints, the content API and the deploy hook. `internal/core/article.go` turns a note into an article. `web/js/siteui.js` has the dialogs.

**Tech stack:** Go stdlib plus pgx, vanilla JS. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-26-publish-to-site-design.md`

## Constraints

- UI text, code and docs in English; no `innerHTML` for user text; the CSP stays as it is.
- Boots without `DATABASE_URL`.
- Every query is scoped to the signed-in user or to the token's site.

## Review focus

- The note changed on another device or by an AI between reading and publishing: 409, nothing published.
- A picture hasn't synced yet: 409, not an article with a broken picture.
- The plan ends: the site's build fails instead of publishing an empty blog.
- A picture is removed from the note after publishing: the article still has it.
- The hook points at a private address, or a public name that resolves to one: refused.

## Tasks

- [x] **1. Article text.** `core.ArticleOf(text string) Article{Title, Snippet, Body, Tags, Images}` with `internal/core/article_test.go`.
- [x] **2. Storage.** `0016_sites.sql` (`sites`, `articles`); `notesync` deletes articles with the note and keeps their pictures; the account export lists both.
- [x] **3. Deploy hook.** `internal/publish/hook.go`: `checkHookURL`, `publicAddr`, `hookClient`, `Handler.deploy`, tested against private addresses and redirects.
- [x] **4. Endpoints.** `sites.go`, `articles.go`, `content.go`, wired in `cmd/shazydoc/main.go`, with `publish_test.go`.
- [x] **5. App.** `web/js/siteui.js`: Sites in the Account drawer, **Publish to site…** in the note menu and Ctrl/⌘ K.
- [x] **6. Words.** Guide page Integration, features, security, privacy page, roadmap, CLAUDE.md.
- [x] **7. Check.** `npm test`, `go vet`, `go test -race ./...` with a database, and a run through the real app in a browser.
