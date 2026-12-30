# shortlink

A small URL shortener: post a URL, get a seven-character code, and the
code redirects to the URL.

```sh
go run ./cmd/shortlinkd -addr :8080
```

## API

| Method | Path | |
|---|---|---|
| `POST` | `/links` | Shorten `{"url"}`; answers `201` with `{"code"}` |
| `GET` | `/{code}` | `302` redirect to the URL, or `404` |

Links live in memory and are lost on restart.
