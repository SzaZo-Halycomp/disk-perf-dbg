---
description: Close a topic. Merge the base branch in, run the checks, write the final note and status, push and open the PR.
argument-hint: "[--cleanup]"
allowed-tools: Bash(./setup/check.sh*), Bash(./setup/cleanup.sh --list), Bash(./setup/status-file.sh*), Bash(./setup/usage.sh*), Bash(git status*), Bash(git fetch*), Bash(git merge --no-edit origin/*), Bash(git diff*), Bash(git log*), Bash(gh pr view*), Bash(gh pr create*)
---

# /workflow-finish

Close the topic of my current WIP branch so it can be merged (ADR 018). Arguments: `$ARGUMENTS`.

If the argument is `--cleanup`, do only this: run `./setup/cleanup.sh --list`, show its output, and
tell me to delete the listed branches myself with `! ./setup/cleanup.sh` (it asks per branch). Stop there.

Otherwise follow these steps in order. If a step fails, stop and tell me what happened. Do not work around it.

1. **Who and where.** Run `git config team.handle` (empty: stop, tell me to run `./setup/bootstrap.sh`),
   `./setup/base-branch.sh` (`<base>`), `date +%Y-%m-%d`, the time and `hostname`. The branch must be
   `wip/<handle>/<topic>`. If it is not, stop. My status file is the path `./setup/status-file.sh`
   prints (`<status>`, `team/status/<handle>/<host>.md`, ADR 031).

2. **Clean tree.** Run `git status --porcelain`. If there are changes, show them and ask whether they
   belong to this topic. If yes, stage those files and commit `wip(<topic>): <summary>`. If no, stop.

3. **Bring in `<base>`.** Run `git fetch --prune origin`, then `git merge --no-edit origin/<base>`.
   - If the only conflict is my own `<status>`, keep this branch's version:
     `git show :2:<status> > <status>`, `git add` it, `git commit --no-edit`. Other hosts' files
     in `team/status/<handle>/` come in from `<base>` as they are: never edit them.
   - If the conflict is my old `team/status/<handle>.md`, changed here and removed on `<base>`
     (ADR 031): run `./setup/status-file.sh --create`, which moves this branch's version to `<status>`,
     then `git add <status>` and `git commit --no-edit`.
   - Conflicts in the shared files that `docs/onboarding/merge-conflicts.md` covers (index tables,
     settings lists, file lists, AGENTS map rows), when that file exists: resolve them by its rules,
     keep my status file as above, run its checks, show me the resolved hunks and ask before
     `git commit --no-edit`. If I say no, run `git merge --abort` and stop.
   - Any other conflict: list the files, run `git merge --abort`, explain, and stop. I resolve it.

4. **Checks.** Run `./setup/check.sh`. If anything fails, show the failing part and stop. If a check
   was skipped (tool missing), say which; CI will run it.

5. **ADR review.** If `.claude/agents/adr-reviewer.md` exists, run
   `git diff origin/<base>...HEAD > "$(git rev-parse --git-dir)/team-review.diff"`, then the
   `adr-reviewer` subagent with "Review branch `<branch>`. The diff is in `<that path>`." (ADR 025).
   If `Findings` or `Needs a decision` is above 0, show them and ask whether to continue. Put both
   count lines in the PR body.

6. **Final session note**, as `/workflow-handoff` step 3 describes (`team/sessions/README.md` format). Next
   steps: what the reviewer should look at, then "after the merge: run `./setup/cleanup.sh`".

7. **Status file** `<status>` (this machine's only): Updated (date, time, hostname), Last session note. Move
   the topic from "Now" to the top of "Done recently" as one line ending with "(PR to `<base>`)";
   keep at most 5 items there. Remove this topic's items from "Next". Keep `Issue:` if present.

8. **Usage.** Run `./setup/usage.sh --collect`; stage the file it prints. On failure, tell me and continue.

9. **Changelog.** If the topic changes anything a user of this repo sees, make sure it is recorded.
   If the `changes/unreleased/` folder exists, that means the fragment `changes/unreleased/<handle>-<topic>.md`
   (ADR 021; `./setup/release.sh --check` must pass), and `CHANGELOG.md` stays untouched. Otherwise
   add it to `CHANGELOG.md` under `[Unreleased]`.

10. **Commit and push.** Run `git status`, stage only this session's files, commit
    `wip(<topic>): finish` (the gitleaks hook runs; never `--no-verify`), and
    `git push -u origin wip/<handle>/<topic>`.

11. **PR.** If `gh pr view --json url` finds a PR for this branch, the push has updated it: use that
    link. Otherwise run `gh pr create --base <base> --title "<type>: <summary>" --body-file -` with:
    a short summary (bullets), a test plan, `Session note: <path>`, and `Closes #<n>` when the status
    file has `Issue: #<n>`. Without `gh`, give me the compare link from the push output instead.

12. **Report in at most 5 lines:** the PR link, the check results (and anything skipped), the reviewer
    result, and "after the merge (squash, ADR 011): run `./setup/cleanup.sh` yourself".

Rules: follow `AGENTS.md`. Never merge the PR, never push to `<base>`, never delete branches here.
