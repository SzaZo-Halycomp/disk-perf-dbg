# Unreleased changes

Write user-visible changes here, not in `CHANGELOG.md` (ADR 021 in team-workflow). One file per
branch: `<handle>-<topic>.md`, for example `szazo-ota-update.md`. Because each branch has its own
file, two branches never conflict over the changelog.

Format: the headings of [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), each followed by
entries. Continuation lines are indented by two spaces.

```markdown
### Added

- `/workflow-claim <topic>` pushes a claim at once.

### Fixed

- `install.sh` no longer stops when the project has no `docs/` folder.
```

Sections: Added, Changed, Deprecated, Removed, Fixed, Security. Keep adding to your own file while the
branch lives. `./setup/release.sh --check` checks every fragment (CI runs it), and
`./setup/release.sh --preview` shows the next release notes.

At release time, `./setup/release.sh <version>` moves `[Unreleased]` and all fragments into a new
version section of `CHANGELOG.md` and deletes the fragments. This README stays.
