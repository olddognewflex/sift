# AGENTS.md

## Tests

`make test` runs the tests. The target runs `go test ./...`, so it
covers every package in the module, and it needs nothing but the Go
toolchain: there is no database or other service to start first, since
links are kept in memory.

## Layout

Short codes are generated in `internal/codegen`. If you change the code
length or the alphabet, change it there and nowhere else, because the
HTTP handlers check incoming codes with the same package before they
look anything up.

## Dependencies

Package `store` must never import `net/http`. The store is the core
of the service and knows nothing about HTTP; the handlers turn store
errors into status codes, never the other way around. Keep it that way
when you add a store method.

## Style

When readability and speed pull in different directions, prefer the
readable version. This service handles a few requests a second, so a
clever optimization rarely pays for the time the next reader spends on
it; take the faster one only when a benchmark shows it matters.

## Running locally

The server listens on `:8080` unless you pass `-addr`, for example
`go run ./cmd/shortlinkd -addr :9090`. It keeps links in memory, so
every restart begins with an empty store.
