# Development

How to run, build and test Shazydoc on your machine. For contribution rules, see [CONTRIBUTING.md](../CONTRIBUTING.md).

## Run locally

Requires Node 22+ and Go 1.27.5+.

```sh
npm ci
npm run build          # bundle into web/dist (required before go run/build)
go run ./cmd/shazydoc  # http://localhost:8080
```

Use `npm run watch` to rebuild automatically while editing `web/js`. Change the port with `PORT=8099`.

Without `DATABASE_URL` the server runs in local mode: no accounts, the account button stays hidden.

## With accounts

```sh
docker compose up -d   # PostgreSQL 17 on 127.0.0.1:5432 (also creates shazydoc_test)
DATABASE_URL=postgres://shazydoc:shazydoc@127.0.0.1:5432/shazydoc?sslmode=disable \
PUBLIC_URL=http://localhost:8080 go run -tags devlogin ./cmd/shazydoc
```

Migrations run on startup. Sign-in is Google only, so for local work `-tags devlogin` puts a small page behind **Continue with Google** where you type any address and are signed in. It is for this machine only: the code isn't in normal builds (the Docker image included), a binary that has it refuses to start unless `PUBLIC_URL` is localhost, and it doesn't answer other machines or proxied requests. To try the real thing, set `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` with `http://localhost:8080/auth/google/callback` as a redirect URI; then the local page is off.

Without `SMTP_HOST`, workspace invites aren't emailed; sign in as the invited address to accept one.

If Postgres refuses the password for `localhost`, another Postgres on your machine may be answering on IPv6 (`::1`). The compose file only listens on `127.0.0.1`, so use that address in the URL.

## Tests

```sh
npm test               # tag parser, LWW, export (node --test)
go test ./...          # Go tag parser (same vectors), server & security headers, auth unit tests
npm audit

# Auth integration tests against a real database (they drop and recreate its public schema):
TEST_DATABASE_URL=postgres://shazydoc:shazydoc@127.0.0.1:5432/shazydoc_test?sslmode=disable go test -race ./...
```

The tests sign in through a stand-in for Google's token endpoint. `go test -tags devlogin ./internal/auth` also covers the local sign-in.

Without `TEST_DATABASE_URL` the integration tests are skipped. CI runs them against a PostgreSQL service container.

The JS and Go tag parsers are tested against the same file: `shared/test-vectors/tags.json`. Change tag rules there first.

