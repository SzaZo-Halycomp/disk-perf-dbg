#!/usr/bin/env bash
# Checks that every doc under docs/ is listed in docs/INDEX.md (ADR 003)
# and that the root AGENTS.md stays under 100 lines.
set -eu
cd "$(git rev-parse --show-toplevel)"
fail=0

if [ -f docs/INDEX.md ]; then
  for f in $(cd docs && find . -name '*.md' ! -name INDEX.md ! -name CLAUDE.md | sed 's|^\./||' | sort); do
    if ! grep -qF "($f)" docs/INDEX.md; then
      echo "docs/INDEX.md does not list docs/$f"; fail=1
    fi
  done
fi

if [ -f AGENTS.md ]; then
  n=$(wc -l < AGENTS.md | tr -d ' ')
  if [ "$n" -ge 100 ]; then echo "AGENTS.md has $n lines (must be under 100)"; fail=1; fi
fi

if [ "$fail" -eq 0 ]; then echo "check-index: ok"; fi
exit "$fail"
