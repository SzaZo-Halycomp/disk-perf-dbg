---
description: Review my WIP branch against the accepted ADRs (read-only). Reports conflicts with ADRs, missing ADRs and missing index or changelog entries.
allowed-tools: Bash(./setup/base-branch.sh), Bash(git fetch*), Bash(git diff*), Bash(git branch*)
---

# /workflow-review

Run the ADR reviewer on my current branch (ADR 025). It changes nothing.

1. Run `./setup/base-branch.sh` (`<base>`), `git branch --show-current` and `git fetch origin <base>`.
2. Run `git diff origin/<base>...HEAD > "$(git rev-parse --git-dir)/team-review.diff"`. If the
   file is empty, say "nothing to review against `<base>`" and stop.
3. Run the `adr-reviewer` subagent with: "Review branch `<branch>`. The diff is in
   `<git-dir>/team-review.diff`." Use the path from step 2.
4. Show its report as it is. If `Findings` is above 0, add one line: fix them, or record the
   decision in an ADR (ADR 007), then run `/workflow-review` again. If `Needs a decision` is above 0,
   ask me to decide each item; both counts must be 0 for a merge without a person (ADR 025).

Do not edit files here, even to fix a finding, unless I ask.
