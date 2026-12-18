---
description: Upgrade this project to the newest team-workflow release. Checks, previews, and after my yes runs the upgrade, which opens a PR.
allowed-tools: Bash(./setup/workflow-update.sh --check), Bash(./setup/workflow-update.sh --dry-run --yes)
---

# /workflow-update

Upgrade this project to the newest team-workflow release (ADR 016, 022, 028). Follow these steps
in order. If a step fails, stop and tell me what it printed. Do not work around it.

1. **In team-workflow itself?** If this repo has `install.sh` and `template/files/`, say "This is
   team-workflow itself: nothing to update. Releases are made here (ADR 028)." and stop.
2. **Check.** Run `./setup/workflow-update.sh --check`. If it says "up to date", tell me in one
   line and stop. If it explains why it cannot check (no clone, unknown version), show that line,
   say what would fix it, and stop.
3. **Clean tree.** Run `git status --porcelain`. If there are changes, stop and ask me to commit or
   `/workflow-handoff` first. The upgrade works on its own branch, `wip/<handle>/team-workflow-update`.
4. **Preview.** Run `./setup/workflow-update.sh --dry-run --yes`. Show me, briefly: the version
   change, the managed files it would update or remove, files it keeps because they were edited
   here, and the team-workflow changes it lists. Point me to `CHANGELOG.md` in the clone for details.
5. **Ask.** One question: "Run the upgrade? It creates the branch, commits, pushes and opens a PR."
   Do nothing more without my yes.
6. **Upgrade.** After my yes, run `./setup/workflow-update.sh --yes`. Show the PR link and the
   "Left to do by hand" list it prints. Then say that the new commands are in use after the PR is
   merged, and that I should run `/clear` and `/workflow-start` on that branch or on the base.

The upgrade keeps the project's CI runner (`runner=` in `.team-workflow-version`; a project without
it moves to the self-hosted runner). To change it, I run `! ./setup/workflow-update.sh --runner <labels>`
myself, for example `--runner ubuntu-latest` for GitHub's machines (ADR 034).

Rules: follow `AGENTS.md`. Do not edit managed files by hand (ADR 016, 019): the upgrade does it.
