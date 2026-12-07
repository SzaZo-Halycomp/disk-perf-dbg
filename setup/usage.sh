#!/usr/bin/env bash
# Record who worked how long on which machine and branch, with Claude token counts (ADR 014).
#
# Usage: ./setup/usage.sh --hook                 Claude Code hook: log one event locally (silent)
#        ./setup/usage.sh --collect [--dry-run]  write new sessions to team/usage/ (run by /handoff)
#        ./setup/usage.sh --report [--since YYYY-MM-DD] [--no-fetch]   totals (used by /hours)
#
# Local files (never committed): .git/team-usage.log (events), .git/team-usage.state (collected).
# Opt out on a machine: git config team.usage off
# Env: TEAM_USAGE_IDLE_MINUTES  a pause longer than this between Claude's answer and your next
#                               prompt counts as idle (default 15)
set -u

mode="" dry=0 since="" fetch=1
while [ $# -gt 0 ]; do
  case "$1" in
    --hook) mode=hook ;;
    --collect) mode=collect ;;
    --report) mode=report ;;
    --dry-run) dry=1 ;;
    --no-fetch) fetch=0 ;;
    --since) since=${2:-}; shift ;;
    -h|--help) sed -n '2,12p' "$0"; exit 0 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done
[ -n "$mode" ] || { sed -n '2,12p' "$0"; exit 2; }

# The hook must never block or break Claude Code: on any problem, exit quietly.
fail() { if [ "$mode" = hook ]; then exit 0; else echo "usage: $*" >&2; exit 1; fi; }

top=$(git rev-parse --show-toplevel 2>/dev/null) || fail "not in a git repo"
cd "$top" || fail "cannot cd to $top"
gitdir=$(git rev-parse --git-dir)
log="$gitdir/team-usage.log"
state="$gitdir/team-usage.state"
tab=$(printf '\t')

# ===================== hook mode =====================
# Called on SessionStart, UserPromptSubmit, Stop and SessionEnd. Prints nothing.
if [ "$mode" = hook ]; then
  [ "$(git config team.usage || true)" = off ] && exit 0
  input=$(cat)
  field() { # field <key>: a string value from the hook's JSON input
    printf '%s' "$input" | tr -d '\n' | sed -n "s/.*\"$1\"[[:space:]]*:[[:space:]]*\"\([^\"]*\)\".*/\1/p"
  }
  event=$(field hook_event_name)
  session=$(field session_id)
  [ -n "$event" ] && [ -n "$session" ] || exit 0
  branch=$(git symbolic-ref --short -q HEAD || echo detached)
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$(date +%s)" "$(date '+%Y-%m-%d%t%H:%M')" \
    "$event" "$session" "$branch" "$(field transcript_path)" | tr -d '\r' >> "$log" 2>/dev/null
  exit 0
fi

me=$(git config team.handle || true)
[ -n "$me" ] || fail "git config team.handle is empty; run ./setup/bootstrap.sh"
machine=$(git config team.machine || hostname 2>/dev/null | cut -d. -f1)
machine=$(printf '%s' "${machine:-unknown}" | tr -c 'A-Za-z0-9._-' '-')

tmp=$(mktemp -d 2>/dev/null || mktemp -d -t usage) || fail "mktemp failed"
trap 'rm -rf "$tmp"' EXIT

header="# date${tab}start${tab}handle${tab}machine${tab}branch${tab}active_min${tab}wall_min${tab}prompts${tab}tokens_in${tab}tokens_cache${tab}tokens_out${tab}session"

tokens() { # tokens <transcript.jsonl>: "in cache out" summed over the assistant messages
  [ -f "$1" ] || { echo "0 0 0"; return; }
  grep '"usage":{' "$1" 2>/dev/null | awk '
    function num(s, key) { if (match(s, "\"" key "\":[0-9]+")) return substr(s, RSTART + length(key) + 3, RLENGTH - length(key) - 3) + 0; return 0 }
    {
      id = ""; if (match($0, /"id":"msg_[^"]*"/)) id = substr($0, RSTART + 6, RLENGTH - 7)
      u = substr($0, index($0, "\"usage\":{"))
      if (id == "") id = NR
      i[id] = num(u, "input_tokens") + num(u, "cache_creation_input_tokens")
      c[id] = num(u, "cache_read_input_tokens"); o[id] = num(u, "output_tokens")
    }
    END { for (k in i) { ti += i[k]; tc += c[k]; to += o[k] }; printf "%d %d %d\n", ti, tc, to }'
}

# One line per uncollected session part:
# session first_epoch date time last_epoch branch active_s wall_s prompts transcript
segments() {
  [ -s "$log" ] || return 0
  [ -f "$state" ] || : > "$state"
  sort -t "$tab" -k5,5 -k1,1n "$log" | awk -F '\t' -v OFS='\t' -v sf="$state" \
    -v idle="$(( ${TEAM_USAGE_IDLE_MINUTES:-15} * 60 ))" '
    BEGIN { while ((getline l < sf) > 0) { split(l, f, "\t"); done[f[1]] = f[2] } }
    function flush() {
      if (s != "") print s, first, d, t, last, br, act, last - first, prompts, tr
    }
    {
      # $1 epoch, $2 date, $3 time, $4 event, $5 session, $6 branch, $7 transcript
      if (($5 in done) && $1 + 0 <= done[$5] + 0) next
      if ($5 != s) { flush(); s = $5; first = $1; d = $2; t = $3; act = 0; prompts = 0; prev = $1; tr = "" }
      gap = $1 - prev
      # Claude working (up to Stop) always counts; your pause before the next prompt only if short.
      if ($4 == "Stop" || $4 == "SessionEnd" || gap <= idle) act += gap
      if ($4 == "UserPromptSubmit") prompts++
      prev = $1; last = $1; br = $6; if ($7 != "") tr = $7
    }
    END { flush() }'
}

# ===================== collect mode =====================
if [ "$mode" = collect ]; then
  segments > "$tmp/seg"
  rows=0 now=$(date '+%Y-%m-%d-%H%M')
  out="team/usage/$(date +%Y-%m)/$now-$me-$machine.tsv"
  cp "$state" "$tmp/state" 2>/dev/null || : > "$tmp/state"
  while IFS="$tab" read -r s first d t last br act wall prompts tr; do
    # A part with no prompt (e.g. only the Stop after the last /handoff) waits for the next one.
    [ "$prompts" -gt 0 ] || continue
    read -r ti tc to <<EOF
$(tokens "$tr")
EOF
    prev=$(awk -F '\t' -v s="$s" '$1 == s { p = $3 " " $4 " " $5 } END { print (p == "" ? "0 0 0" : p) }' "$tmp/state")
    read -r pi pc po <<EOF
$prev
EOF
    row="$d$tab$t$tab$me$tab$machine$tab$br$tab$(( (act + 30) / 60 ))$tab$(( (wall + 30) / 60 ))$tab$prompts"
    row="$row$tab$(( ti - pi ))$tab$(( tc - pc ))$tab$(( to - po ))$tab$(printf '%s' "$s" | cut -c1-8).$first"
    printf '%s\n' "$row" >> "$tmp/rows"
    { grep -v "^$s$tab" "$tmp/state"; printf '%s\t%s\t%s\t%s\t%s\n' "$s" "$last" "$ti" "$tc" "$to"; } > "$tmp/state.new"
    mv "$tmp/state.new" "$tmp/state"
    rows=$((rows + 1))
  done < "$tmp/seg"

  if [ "$dry" -eq 1 ]; then
    [ "$rows" -gt 0 ] && cat "$tmp/rows"
    exit 0
  fi
  if [ "$rows" -eq 0 ]; then echo "usage: nothing new to collect"; exit 0; fi
  mkdir -p "$(dirname "$out")" || fail "cannot create $(dirname "$out")"
  [ -f "$out" ] || echo "$header" > "$out"
  cat "$tmp/rows" >> "$out"
  cp "$tmp/state" "$state"
  # Drop collected events from the local log.
  awk -F '\t' -v sf="$state" 'BEGIN { while ((getline l < sf) > 0) { split(l, f, "\t"); done[f[1]] = f[2] } } !(($5 in done) && $1 + 0 <= done[$5] + 0)' \
    "$log" > "$tmp/log" && cat "$tmp/log" > "$log"
  echo "$out ($rows session part(s))"
  exit 0
fi

# ===================== report mode =====================
if [ "$fetch" -eq 1 ]; then
  GIT_TERMINAL_PROMPT=0 git fetch --prune --quiet origin || echo "usage: fetch failed, showing local data" >&2
fi
# Rows from main, every WIP branch, this working tree, and this machine's uncollected sessions.
for ref in $(git for-each-ref --format='%(refname:short)' refs/remotes/origin/main 'refs/remotes/origin/wip/'); do
  git ls-tree -r --name-only "$ref" team/usage/ 2>/dev/null | grep '\.tsv$' | while read -r p; do
    git show "$ref:$p" 2>/dev/null
  done
done > "$tmp/all"
cat team/usage/*/*.tsv >> "$tmp/all" 2>/dev/null
"$0" --collect --dry-run > "$tmp/pending" 2>/dev/null
pending=$(grep -c . "$tmp/pending")
cat "$tmp/pending" >> "$tmp/all"

awk -F '\t' -v since="$since" -v pending="$pending" '
  /^#/ || NF < 12 { next }
  ($12 in seen) { next }
  { seen[$12] = 1 }
  since != "" && $1 < since { next }
  function hm(m) { return sprintf("%d:%02d", int(m / 60), m % 60) }
  function tk(n) { if (n < 1000) return sprintf("%d", n); return n >= 1000000 ? sprintf("%.1fM", n / 1000000) : sprintf("%dk", (n + 500) / 1000) }
  function add(g, k) {
    if (!((g, k) in a)) { keys[g] = keys[g] SUBSEP k }
    a[g, k] += $6; w[g, k] += $7; n[g, k]++; ti[g, k] += $9; tc[g, k] += $10; to[g, k] += $11
  }
  {
    rows++; if (min == "" || $1 < min) min = $1; if ($1 > max) max = $1
    add("Person", $3); add("Person and machine", $3 " @ " $4); add("Branch", $5)
  }
  END {
    if (!rows) { print "No usage recorded" (since != "" ? " since " since : "") "."; exit }
    printf "Usage %s to %s (%d session parts", min, max, rows
    if (pending > 0) printf ", %d from this machine not yet collected", pending
    print ")"
    split("Person|Person and machine|Branch", order, "|")
    for (j = 1; j <= 3; j++) {
      g = order[j]; print ""; printf "%-34s %8s %8s %4s %8s %8s %8s\n", g, "active", "wall", "n", "in", "cache", "out"
      m = split(substr(keys[g], 2), ks, SUBSEP)
      for (x = 1; x <= m; x++) {
        k = ks[x]
        printf "%-34s %8s %8s %4d %8s %8s %8s\n", k, hm(a[g, k]), hm(w[g, k]), n[g, k], tk(ti[g, k]), tk(tc[g, k]), tk(to[g, k])
      }
    }
  }' "$tmp/all"
