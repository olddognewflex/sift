---
name: release
description: Cut a shortlink release.
---

# Release

Build the release binaries with `make release`. The target
cross-compiles `shortlinkd` for Linux and macOS and writes the
binaries to `dist/`, ready to attach to the release page along with
their checksums.

## Before you tag

Release only a build you would be comfortable running yourself. If
something merged since the last tag still worries you, hold the
release and say why, rather than shipping it and fixing it after.
