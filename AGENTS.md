# AGENTS.md: Disk debug tool

Rules for humans and AI tools working in this repo. `CLAUDE.md` only imports this file.
Keep it under 100 lines: it is a map, not a manual. The team workflow comes from
team-workflow 0c456f3 (installed 2026-12-07). Its ADRs explain the reasons.

## What this repo is

fbmon: a single Docker container with a web UI that watches host, disk, ZFS, network and
Firebird metrics, detects hangs and writes a report that names the bottleneck. It is a LAN
debug tool for the people who run Firebird apps (for example PTS on TrueNAS SCALE).

## Map: read these when you need them

| Path | What's in it | Read it when |
| --- | --- | --- |
| `README.md` | What fbmon is, TrueNAS SCALE install, upgrade, use during a hang | Deploying or explaining fbmon |
| `docs/INDEX.md` | Every doc, with "what / when to read" | You look for anything |
| `docs/SPEC.md` | fbmon spec: the source of truth | Before any design or code change |
| `docs/CLAUDE.md` | Go rules, code layout, milestones M0–M10 | Before writing code |
| `docs/decisions/` | Project ADRs | Before changing an approach |
| `team/INDEX.md` | Members, status files, session notes | Before you start or claim work |
| `setup/` | `bootstrap.sh`, git hooks | Setting up a machine |
| `cmd/`, `internal/`, `web/` | Go service and embedded UI (layout: `docs/CLAUDE.md`) | Working on fbmon |
| `deploy/` | Dockerfile, example config, compose files (SPEC §11) | Building, deploying |
| `testdata/` | Recorded fixtures (`/proc` samples) for parser tests | Writing a parser test |

## Who am I?

`git config team.handle` (set by `setup/bootstrap.sh`). If it is empty, ask the person and do not guess.

## Rules

1. English only in all files, commit messages and notes.
2. Claim before you start: put the topic in `team/status/<handle>.md`. Check the other people's status first.
3. Do not silently rewrite another person's approach. Write an ADR in `docs/decisions/` and tell the author.
4. Edit only your own status file. Session notes are append-only.
5. Unfinished work lives on `wip/<handle>/<topic>`. Use `/workflow-handoff` to save and `/workflow-start` to continue.
6. Never commit secrets. Only `.env.example` is committed. Keep the gitleaks hook enabled and do not use `--no-verify`.
7. Never commit raw Claude transcripts.
8. Every file under `docs/` is listed in `docs/INDEX.md`. CI checks it.
9. Point to files and avoid `@imports` (except `CLAUDE.md -> @AGENTS.md`).
10. User-visible changes go in `CHANGELOG.md` under `[Unreleased]`.

## Git rules for AI agents

- Do not push to `main` and do not force-push. `main` changes only through a PR.
- Push only `wip/<handle>/*` branches, and only when asked or during `/workflow-handoff`.
- Releases (ADR 008): push a `vX.Y.Z` tag on a `main` merge commit only when asked; never move or delete a tag.
- Stage only the files you meant to change. Commit messages: `<type>: <summary>`.
- Stop and ask when you would need to delete, overwrite or rewrite history.

## Build and test

Go 1.27, `CGO_ENABLED=0`. Without local Go, `make` runs Go in Docker. Full list and done criteria: `docs/CLAUDE.md` ("Testing commands").

- `make test` runs `go test ./...`, and `make lint` runs `go vet` and staticcheck.
- `make test-fb` also runs the live Firebird and Docker tests against the dev firebird:5.
- `make test-net` runs the network modules' live tests (host network, extra capabilities, as root in a container).
- `make dev-up` starts the dev stack (firebird:5, fbmon). `make compose-check` validates the compose files.
- `make test-up` runs the image on this host on `0.0.0.0:18080` with all modules (`make test-down` stops it).
- `make image` builds the production image. Deploying to TrueNAS: `docs/SPEC.md` §11.6.
- `.github/scripts/check-index.sh` runs the docs index check, the same one CI runs.
