# shazydoc.

Local-first Markdown notes for people and teams who write docs with AI. Hosted at [shazydoc.cloud](https://shazydoc.cloud).

Notes live in your browser and the app works without an account. Sign in to sync across devices, work in team workspaces with roles, and let your own AI tools read and write your notes over MCP. One Go binary serves everything; PostgreSQL is only needed for accounts.

## Features

- **Local first:** notes are kept in IndexedDB; no account needed. Export to Markdown, HTML, PDF or a ZIP backup.
- **Writing:** Markdown editor with tags, `[[note links]]`, pasted images, Mermaid diagrams and version history.
- **Templates:** 9 built-in templates (ADR, PRD, Gherkin feature, HLA, RFC, bug report, meeting notes, API contract, frontend integration) plus the Spec before code pack (state, discovery, recon, BRD, SRD, plan, verification, handoff), free on every plan.
- **Sync and sharing:** cloud sync with last-write-wins (the losing version goes to history) and read-only share links.
- **Team workspaces:** owner, editor and viewer roles, Role Lens to show each role only what it needs, and an audit log.
- **AI access:** a personal MCP server (read-only, propose only or read & write), workspace MCP servers that propose changes into a review queue, an AI Context Pack and a CLI.

## Quick start

Requires Node 22+ and Go 1.27.5+.

```sh
npm ci
npm run build
go run ./cmd/shazydoc   # http://localhost:8080
```

Without `DATABASE_URL` it runs in local mode with no accounts. To run with accounts and to run the tests, see [docs/development.md](docs/development.md).

## Documentation

- [Development](docs/development.md): run locally, with accounts, tests
- [Self-hosting](docs/self-hosting.md): deploy, environment variables, plans, database roles, backups
- [Features](docs/features.md): links, templates, images, version history, share links
- [AI access (MCP)](docs/mcp.md): personal MCP, workspace AI, review queue, CLI
- [Security](docs/security.md) and [reporting a vulnerability](SECURITY.md)
- [All docs](docs/README.md): roadmap, architecture, design and planning

## Open core

The code in this repository is the open core of Shazydoc. You can run it yourself, and the hosted service at shazydoc.cloud runs the same code with paid plans for bigger sync quotas and team workspaces. Payments are not built yet.

## License

Copyright (C) 2026 the Shazydoc authors.

Shazydoc is licensed under the [GNU Affero General Public License v3.0](LICENSE) (`AGPL-3.0-only`). You can use, change and self-host it. If you change it and let other people use it over a network, you must offer them your changed source code under the same license.

The license doesn't cover the Shazydoc name or logo; see [TRADEMARKS.md](TRADEMARKS.md).
