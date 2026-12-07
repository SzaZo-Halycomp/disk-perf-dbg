#!/usr/bin/env bash
# Show who works on what, read from the status files on everyone's WIP branches (ADR 013).
#
# Usage: ./setup/who.sh [--no-fetch]   full report (used by /who)
#        ./setup/who.sh --hook          quiet check for the Claude Code prompt hook:
#                                       prints nothing unless a teammate's WIP branch changed
#
# Env: TEAM_WHO_FETCH_MINUTES  minimum minutes between fetches in --hook mode (default 5)
set -u

mode=report fetch=1
case "${1:-}" in
  --hook) mode=hook ;;
  --no-fetch) fetch=0 ;;
  -h|--help) sed -n '2,8p' "$0"; exit 0 ;;
  "") ;;
  *) echo "Unknown option: $1" >&2; exit 2 ;;
esac

# The hook must never block or break a prompt: on any problem, exit quietly.
fail() { if [ "$mode" = hook ]; then exit 0; else echo "who: $*" >&2; exit 1; fi; }

top=$(git rev-parse --show-toplevel 2>/dev/null) || fail "not in a git repo"
cd "$top" || fail "cannot cd to $top"
gitdir=$(git rev-parse --git-dir)
me=$(git config team.handle || true)
[ -n "$me" ] || fail "git config team.handle is empty; run ./setup/bootstrap.sh"

# --- fetch (throttled in hook mode) ---
stamp="$gitdir/team-who.fetched"
if [ "$mode" = hook ]; then
  mins=${TEAM_WHO_FETCH_MINUTES:-5}
  if [ -z "$(find "$stamp" -mmin "-$mins" 2>/dev/null)" ]; then
    GIT_TERMINAL_PROMPT=0 git fetch --prune --quiet origin >/dev/null 2>&1 && touch "$stamp"
  fi
elif [ "$fetch" -eq 1 ]; then
  GIT_TERMINAL_PROMPT=0 git fetch --prune --quiet origin || echo "who: fetch failed, showing local data" >&2
  touch "$stamp"
fi

base=origin/main
git rev-parse --verify -q "$base" >/dev/null || fail "no $base; run git fetch"

# --- helpers ---
status_of() { # status_of <ref> <handle>: the status file at that ref (empty if none)
  git show "$1:team/status/$2.md" 2>/dev/null
}
claims() { # stdin: status file -> the bullet lines under "## Now (claimed)"
  awk '/^## /{on=($0 ~ /^## Now/); next} on && /^- /{sub(/^- /, ""); print}'
}
updated() { # stdin: status file -> the "Updated" value
  sed -n 's/^- \*\*Updated:\*\* *//p' | head -n 1
}
changed_files() { # changed_files <ref>: files changed on ref since it left main (status/notes excluded)
  git diff --name-only "$base...$1" 2>/dev/null | grep -v '^team/status/' | grep -v '^team/sessions/'
}
my_files() { # committed on this branch, plus uncommitted and untracked
  { changed_files HEAD
    git diff --name-only HEAD 2>/dev/null
    git ls-files --others --exclude-standard
  } | grep -v '^team/status/' | grep -v '^team/sessions/' | sort -u
}

cur=$(git symbolic-ref --short -q HEAD || echo "")
my_topic=""
case "$cur" in "wip/$me/"*) my_topic=${cur#"wip/$me/"} ;; esac

tmp=$(mktemp -d 2>/dev/null || mktemp -d -t who) || fail "mktemp failed"
trap 'rm -rf "$tmp"' EXIT
my_files > "$tmp/mine"

overlap() { # overlap <ref>: print files changed both here and on ref
  changed_files "$1" | sort -u > "$tmp/theirs"
  comm -12 "$tmp/mine" "$tmp/theirs"
}

# All teammates' WIP branches, newest first: "<ref> <sha> <date>"
git for-each-ref --sort=-committerdate \
  --format='%(refname:short) %(objectname) %(committerdate:short)' 'refs/remotes/origin/wip/' \
  > "$tmp/refs"

# ===================== hook mode =====================
if [ "$mode" = hook ]; then
  state="$gitdir/team-who.state"
  grep -v "^origin/wip/$me/" "$tmp/refs" | awk '{print $1, $2}' | sort > "$tmp/now"
  [ -f "$state" ] || : > "$state"
  if cmp -s "$tmp/now" "$state"; then exit 0; fi
  # New or moved branches (deleted ones are not worth a message).
  comm -13 "$state" "$tmp/now" > "$tmp/new"
  cp "$tmp/now" "$state"
  [ -s "$tmp/new" ] || exit 0

  out=""
  while read -r ref _sha; do
    rest=${ref#origin/wip/}; who=${rest%%/*}; topic=${rest#*/}
    claim=$(status_of "$ref" "$who" | claims | head -n 1)
    line="team: $who updated $ref${claim:+ ($claim)}"
    files=$(overlap "$ref" | tr '\n' ' ')
    if [ -n "$my_topic" ] && [ "$topic" = "$my_topic" ]; then
      line="$line. CONFLICT: same topic as your branch $cur"
    fi
    if [ -n "$files" ]; then
      line="$line. OVERLAP with your changes: $files"
    fi
    out="$out$line
"
  done < "$tmp/new"
  printf '%s' "$out"
  case "$out" in
    *CONFLICT*|*OVERLAP*) echo "team: tell the user before you edit these files (AGENTS.md rule 3, ADR 007)." ;;
  esac
  exit 0
fi

# ===================== report mode =====================
echo "Team status (WIP branches on origin, newest first). You: $me${cur:+ on $cur}"
echo
seen=" "
while read -r ref _sha date; do
  rest=${ref#origin/wip/}; who=${rest%%/*}
  case "$seen" in *" $who "*) ;; *) seen="$seen$who " ;; esac
  started=$(git log --reverse --format=%cs "$base..$ref" 2>/dev/null | head -n 1)
  st=$(status_of "$ref" "$who")
  echo "$who  $ref"
  echo "    started ${started:-?} (first commit not on main), last commit $date"
  [ -n "$st" ] && echo "    status updated: $(printf '%s\n' "$st" | updated)"
  c=$(printf '%s\n' "$st" | claims)
  if [ -n "$c" ]; then printf '%s\n' "$c" | sed 's/^/    claims /'; else echo "    claims (none in status file)"; fi
  if [ "$who" != "$me" ]; then
    t=${rest#*/}
    if [ -n "$my_topic" ] && [ "$t" = "$my_topic" ]; then echo "    CONFLICT: same topic as your branch $cur"; fi
    f=$(overlap "$ref" | tr '\n' ' ')
    [ -n "$f" ] && echo "    OVERLAP with your changes: $f"
  fi
  echo
done < "$tmp/refs"

# People with a status file on main but no WIP branch.
for f in $(git ls-tree --name-only "$base" team/status/ 2>/dev/null); do
  h=$(basename "$f" .md)
  case "$h" in _*) continue ;; esac
  case "$seen" in *" $h "*) continue ;; esac
  st=$(status_of "$base" "$h")
  echo "$h  (no WIP branch; status on main, updated $(printf '%s\n' "$st" | updated))"
  printf '%s\n' "$st" | claims | sed 's/^/    claims /'
  echo
done
