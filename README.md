# Shazydoc

Local-first Markdown notes. M1 (the MVP) runs 100% in the browser: data lives in IndexedDB, no account needed. A single Go binary embeds the static frontend.

Full plan: `docs/0001_roadmap.md`. Phase 1 milestones: `docs/0004_phase_1_task.md`.

## Run locally

Requires Node 22+ and Go 1.23+.

```sh
npm ci
npm run build          # bundle into web/dist (required before go run/build)
go run ./cmd/shazydoc  # http://localhost:8080
```

Use `npm run watch` to rebuild automatically while editing `web/js`. Change the port with `PORT=8099`.

## Tests

```sh
npm test               # tag parser, LWW, export (node --test)
go test ./...          # Go tag parser (same vectors), server & security headers
npm audit
```

The JS and Go tag parsers are tested against the same file: `shared/test-vectors/tags.json`. Change tag rules there first.

## Deploy (Dokploy)

1. In Dokploy, create an Application with this repo as the source and build type **Dockerfile** (path `Dockerfile`).
2. Container port `8080`. Optional env: `PORT`.
3. Domain `note.shaziadev.id`, with HTTPS enabled (Let's Encrypt via Dokploy's Traefik).
4. Deploy. The image has a `HEALTHCHECK` (`/shazydoc healthcheck` → `GET /healthz`).

The image build runs `npm test` and `go test` itself, so the build fails if tests are red.

The server sends HSTS, so this domain must always be served over HTTPS.

## Security notes

- CSP: `script-src 'self'`, no CDNs. Fonts are self-hosted.
- CodeMirror injects a `<style>`, so `index.html` is served with a random per-response nonce (the server replaces `__CSP_NONCE__`, `Cache-Control: no-store`).
- Mermaid (~5 MB) is downloaded only when a note has a ```` ```mermaid ```` block, rendered in the `/mermaid-frame.html` iframe with its own CSP and `securityLevel: 'strict'`, then shown as an `<img>`.
- Markdown is rendered by `markdown-it` with `html: false`, then DOMPurify.
- All npm versions are pinned exactly in `package.json` + `package-lock.json`.
