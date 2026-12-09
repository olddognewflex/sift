# Versions and releases

Every binary reports a version: `sift --version` prints it, and every run's
`manifest.json` records it as `sift_version`. It traces a run back to the
build that made it, for example when comparing a verify run with its
original audit, or two benchmark results.

## How a build gets its version

The version is the `main.version` variable in `cmd/sift/main.go`, set at
link time with `-ldflags "-X main.version=..."`.

| Build | Version |
| --- | --- |
| `make build`, `make install` in a git checkout | `git describe --tags --match 'v[0-9]*' --always --dirty` |
| `make build VERSION=v0.1.0` | `v0.1.0` (a command-line override; a `VERSION` environment variable is ignored) |
| `make build` outside a git checkout (a source archive), or without a working `git` | `0.1.0-dev` |
| plain `go build ./cmd/sift`, `go install ./cmd/sift` | `0.1.0-dev` |
| `go install github.com/olddognewflex/sift/cmd/sift@v0.1.0` | `0.1.0-dev` (no ldflags) |

`make` only describes the checkout when the directory it runs in (the
repository root, or the `-C` directory) is itself the root of a git
checkout (it has a `.git` entry). A source archive unpacked inside some
other repository is therefore not stamped with that repository's version.
Only `v*` tags count, so a tag that is not a release (say, a benchmark
marker) never shows up in the version.

`git describe` output takes these forms:

| Example | Meaning |
| --- | --- |
| `v0.1.0` | exactly the `v0.1.0` tag |
| `v0.1.0-3-gabc1234` | 3 commits after `v0.1.0`, at commit `abc1234` |
| `abc1234` | commit `abc1234`, with no tag in its history (every build before the first release, and shallow clones fetched without tags) |
| any of the above with `-dirty` | tracked files had uncommitted changes when it was built (untracked files don't count) |

`0.1.0-dev` therefore means "built without a version", not a release.

## Tagging a release

Releases are tagged on `main` with annotated
[semantic version](https://semver.org) tags, `vMAJOR.MINOR.PATCH`. The
first release is `v0.1.0`. Tags are made by a maintainer, by hand; nothing
in the repository creates them.

1. Start from a clean, up-to-date `main`:

   ```sh
   git switch main
   git pull --ff-only
   git status --short          # must print nothing
   ```

2. Check the release candidate:

   ```sh
   make lint test
   ```

3. Tag the commit locally:

   ```sh
   git tag -a v0.1.0 -m "sift v0.1.0"
   ```

4. Confirm the build is stamped with exactly the tag, with no `-dirty`
   or `-N-g<hash>` suffix:

   ```sh
   make build && ./bin/sift --version   # sift version v0.1.0
   ```

   If it is wrong, fix it before pushing: `git tag -d v0.1.0` is safe
   while the tag exists only locally.

5. Push the tag:

   ```sh
   git push origin v0.1.0
   ```

Never move or delete a pushed tag: runs and benchmark results recorded
with that version would then point at different code. If a release is
broken, tag a new patch release instead.

## Other build paths

The repository has no CI workflows and no release tooling (such as
goreleaser), so `make build` and `make install` are the only stamped
builds. Anything added later that builds release binaries must pass the
same `-ldflags "-X main.version=..."`, and must fetch tags (for GitHub
Actions, `actions/checkout` with `fetch-depth: 0`), or `git describe`
falls back to a bare commit hash.
