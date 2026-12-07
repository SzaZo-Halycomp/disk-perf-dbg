---
description: End a session. Write a session note, update my status, commit to my WIP branch and push.
argument-hint: "[topic]"
---

End this working session so that I, on any machine, or a teammate can continue with `/start`.
Optional topic: `$ARGUMENTS`.

Follow these steps in order. If a step fails, stop and tell me what happened.

1. **Who am I.** Run `git config team.handle`. If it is empty, stop and tell me to run
   `./setup/bootstrap.sh`. Get today's date (`date +%Y-%m-%d`), the time and `hostname`.

2. **Branch.** Run `git branch --show-current`.
   - If it is `wip/<handle>/<topic>`, stay on it.
   - Otherwise (for example on `main`), use the given topic, or propose a short topic (lowercase,
     dashes) from this session and ask me to confirm. Then run
     `git switch -c wip/<handle>/<topic>`, which carries the uncommitted changes along.
   - Never commit to `main` and never commit to someone else's `wip/` branch.

3. **Write the session note** at `team/sessions/<YYYY-MM>/<YYYY-MM-DD>-<handle>-<topic>.md`
   (add `-2`, `-3`, and so on if the file exists). Use the format in `team/sessions/README.md`.
   Keep it under about 60 lines and in English. Content:
   - **Done:** facts, with file paths. **Decisions:** link any ADRs written.
   - **Next steps:** numbered and concrete. Step 1 must be doable right away by someone with no
     memory of this chat. Write down anything you would otherwise have to re-explain.
   - Never include transcripts, secrets, tokens, `.env` values or personal data.

4. **Update `team/status/<handle>.md`** (create it from `team/status/_template.md` if missing):
   Updated (date, time, hostname), Branch, Last session note (path), Now (claimed), Next
   (same as the note's next steps), Blocked, Done recently (keep at most 5 items).

5. **Usage.** Run `./setup/usage.sh --collect`. It prints the new `team/usage/...` file, or
   "nothing new to collect". Stage that file in step 7. If it fails, tell me and continue.

6. **Other bookkeeping**, only if this session needs it: add new docs to `docs/INDEX.md`, add
   user-visible changes to `CHANGELOG.md` under `[Unreleased]`, and write an ADR for any approach
   decision.

7. **Commit.** Run `git status`. Stage only files from this session (`git add <paths>`). Never
   stage `.env` or any file that looks like a secret or a transcript. If anything looks wrong, ask.
   Commit with `wip(<topic>): <one-line summary>`. The gitleaks hook runs. If it blocks the
   commit, stop and show me the finding (redacted). Never use `--no-verify`.

8. **Push.** Run `git push -u origin wip/<handle>/<topic>`.

9. **Report in at most 5 lines:** the branch, the note path, the commit hash, and how to continue
   (`/start` or `/start <topic>` on any machine). If the topic is finished, suggest opening a PR to
   `main` (`gh pr create --fill`), but do not open one unless I ask.
