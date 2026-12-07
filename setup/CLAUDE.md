# setup/ folder rules

- Scripts here must run on Linux, macOS (bash 3.2, BSD tools), WSL2 and Git Bash. Avoid `sed -i`,
  `readlink -f`, `declare -A`, `mapfile` and other bash 4 features.
- Scripts must be idempotent: running them twice is safe.
- Do not install software without asking. Print a hint instead. The only exception is
  `bootstrap.sh`, which installs gitleaks (pinned version, checksum-verified, `~/.local/bin`, no sudo)
  because commits are blocked without it. `--no-install` turns this off.
- Run `shellcheck` on every script you change.
