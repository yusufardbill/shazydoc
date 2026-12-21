# Contributing

Thanks for helping. Keep changes small and focused.

- Set up and run the tests as in [docs/development.md](docs/development.md). `npm test`, `go test ./...` and the Postgres integration tests must pass.
- Everything in the product is in English: UI text, config, names, comments, tests, commit messages and docs.
- Follow the rules in [CLAUDE.md](CLAUDE.md) and the [security baseline](docs/architecture/security-baseline.md). In short: keep the CSP strict, never put user text in `innerHTML`, and change tag rules in `shared/test-vectors/tags.json` first.
- Open an issue before a big change, so we can agree on the approach.

Security problems go through [SECURITY.md](SECURITY.md), not public issues.

By sending a contribution, you agree that it is licensed under the same license as the project ([AGPL-3.0](LICENSE)).
