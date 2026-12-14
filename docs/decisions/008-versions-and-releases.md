# 008: Versions and releases: SemVer tags on main

- **Status:** Accepted
- **Date:** 2026-12-14
- **Author:** szazo

## Context

fbmon runs on several machines now (the test host, a TrueNAS, a Raspberry Pi), each
built at a different time. The build already stamps `git describe --always --dirty`
into the binary (UI footer, startup log, `fbmon -version`), but without tags that is
only a commit hash, a build from a `git archive` copy shows `dev`, the image is always
`fbmon:latest` (no way back to the previous one), and `CHANGELOG.md` has only
`[Unreleased]`. Nobody can say which features a running fbmon has.

## Decision

- **Version numbers** follow [SemVer](https://semver.org/): `MAJOR.MINOR.PATCH`. Before
  1.0 a minor bump may change config or behaviour; 1.0.0 comes after M9 (hardening and
  the 24 h soak). The first release is **0.1.0** (M0–M8 and M10 built).
- **Tags** are annotated, named `vX.Y.Z`, and set only on a merge commit on `main`.
  `make` reads the version with `git describe --match 'v[0-9]*' --always --dirty`:
  `v0.1.0` on the tag, `v0.1.0-3-gabc1234` three commits later, `-dirty` with local
  changes. A copy without `.git` builds with `make image VERSION=v0.1.0`.
- **Images:** `make image` tags `fbmon:latest` and `fbmon:<version>` (with `-<arch>`
  for `PLATFORM`), so a NAS can go back to the previous image.
- **A release**, when szazo asks for one:
  1. A PR moves `[Unreleased]` in `CHANGELOG.md` to `[X.Y.Z] - YYYY-MM-DD` and opens a
     new empty `[Unreleased]`.
  2. After it is merged: `git tag -a vX.Y.Z -m "fbmon X.Y.Z" <merge commit>` and
     `git push origin vX.Y.Z`.
  3. `gh release create vX.Y.Z --title "fbmon X.Y.Z" --notes-file <(make -s release-notes V=X.Y.Z)`:
     the notes are that version's CHANGELOG section.
- AI agents may push a `v*` tag (never move or delete one) when the person asks for a
  release; `AGENTS.md` says so next to the branch rule.

## Consequences

- Every running fbmon shows a version that maps to a CHANGELOG section and a commit.
- Releases cost one small PR and two commands; nothing is published automatically
  (no CI release job, no registry push).
- A tag is never moved: a fix after a release is a new patch version.
