#!/usr/bin/env bash
# Set up this machine for the team workflow. Safe to run again.
# Works on Linux, macOS (bash 3.2), Windows via WSL2 or Git Bash. See docs/decisions/009-cross-platform.md
#
# Usage: ./setup/bootstrap.sh [--handle <handle>] [--git-name "<name>"] [--git-email <email>] [--no-install]
#   Installs gitleaks if it is missing (Linux, macOS, WSL). --no-install only prints a hint.
#   Asks for your git name/email if git does not have them yet, and sets them globally.
#   Run it before your first commit: the pre-commit hook needs gitleaks.
set -eu

GITLEAKS_VERSION=8.21.2

handle_arg="" name_arg="" email_arg="" install=1
while [ $# -gt 0 ]; do
  case "$1" in
    --handle) handle_arg="${2:-}"; shift 2 ;;
    --git-name) name_arg="${2:-}"; shift 2 ;;
    --git-email) email_arg="${2:-}"; shift 2 ;;
    --no-install) install=0; shift ;;
    -h|--help) sed -n '2,9p' "$0"; exit 0 ;;
    *) echo "Unknown option: $1" >&2; exit 2 ;;
  esac
done

root=$(git rev-parse --show-toplevel 2>/dev/null) || { echo "Run this inside the git repo." >&2; exit 1; }
cd "$root"

problems=0
ok()   { printf '  [ok]   %s\n' "$1"; }
warn() { printf '  [warn] %s\n' "$1"; }
fail() { printf '  [FAIL] %s\n' "$1"; problems=$((problems + 1)); }

# --- Which OS? ---------------------------------------------------------------
case "$(uname -s)" in
  Darwin) os=mac ;;
  Linux)  if grep -qi microsoft /proc/version 2>/dev/null; then os=wsl; else os=linux; fi ;;
  MINGW*|MSYS*|CYGWIN*) os=gitbash ;;
  *) os=unknown ;;
esac
echo "bootstrap: OS = $os, repo = $root"

hint() { # hint <tool>: print how to install a tool on this OS
  case "$os:$1" in
    mac:claude|*:claude) echo "         install Claude Desktop (Code tab) or: npm install -g @anthropic-ai/claude-code" ;;
    mac:*)               echo "         brew install $1" ;;
    linux:gitleaks|wsl:gitleaks)
      echo "         re-run without --no-install, or: sudo apt install gitleaks" ;;
    linux:*|wsl:*)       echo "         sudo apt install $1   (or your distro's package manager)" ;;
    gitbash:gitleaks)    echo "         winget install gitleaks.gitleaks" ;;
    gitbash:gh)          echo "         winget install GitHub.cli" ;;
    gitbash:shellcheck)  echo "         winget install koalaman.shellcheck" ;;
    *)                   echo "         install $1 with your package manager" ;;
  esac
}

sha256() { # sha256 <file>: print the file's SHA-256 (Linux: sha256sum, macOS: shasum)
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
  else shasum -a 256 "$1" | cut -d' ' -f1; fi
}

# Install gitleaks: Homebrew on macOS if present, otherwise the pinned, checksum-verified
# release binary into ~/.local/bin (no sudo). set -e does not apply inside a function called
# from a condition, so every step checks for errors itself.
install_gitleaks() {
  case "$os" in mac|linux|wsl) ;; *) return 1 ;; esac
  if [ "$os" = mac ] && command -v brew >/dev/null 2>&1; then
    echo "  [..]   brew install gitleaks"
    brew install gitleaks || return 1
    return 0
  fi
  command -v curl >/dev/null 2>&1 || { warn "curl is missing, cannot download gitleaks"; return 1; }
  case "$os" in mac) plat=darwin ;; *) plat=linux ;; esac
  case "$(uname -m)" in
    x86_64|amd64)  arch=x64 ;;
    aarch64|arm64) arch=arm64 ;;
    armv7l)        arch=armv7 ;;
    *) warn "no gitleaks build for $(uname -m)"; return 1 ;;
  esac
  file="gitleaks_${GITLEAKS_VERSION}_${plat}_${arch}.tar.gz"
  base="https://github.com/gitleaks/gitleaks/releases/download/v${GITLEAKS_VERSION}"
  tmp=$(mktemp -d) || return 1
  echo "  [..]   downloading $file to ~/.local/bin"
  if ! curl -fsSL -o "$tmp/$file" "$base/$file" ||
     ! curl -fsSL -o "$tmp/sums.txt" "$base/gitleaks_${GITLEAKS_VERSION}_checksums.txt"; then
    warn "download failed"; rm -rf "$tmp"; return 1
  fi
  expected=$(grep " $file\$" "$tmp/sums.txt" | cut -d' ' -f1)
  if [ -z "$expected" ] || [ "$expected" != "$(sha256 "$tmp/$file")" ]; then
    warn "checksum mismatch for $file, not installing"; rm -rf "$tmp"; return 1
  fi
  if ! mkdir -p "$HOME/.local/bin" || ! tar -xzf "$tmp/$file" -C "$tmp" gitleaks ||
     ! mv "$tmp/gitleaks" "$HOME/.local/bin/gitleaks" || ! chmod +x "$HOME/.local/bin/gitleaks"; then
    warn "could not install into ~/.local/bin"; rm -rf "$tmp"; return 1
  fi
  rm -rf "$tmp"
  case ":$PATH:" in
    *":$HOME/.local/bin:"*) ;;
    *) PATH="$HOME/.local/bin:$PATH"; export PATH
       fail "$HOME/.local/bin is not on your PATH, so the commit hook cannot find gitleaks"
       # shellcheck disable=SC2016 # print the line literally
       echo '         add this to ~/.bashrc or ~/.zshrc, open a new terminal: export PATH="$HOME/.local/bin:$PATH"' ;;
  esac
}

# --- Tools ------------------------------------------------------------------
echo "Tools:"
if command -v git >/dev/null 2>&1; then ok git; else fail "git missing (required)"; hint git; fi
if command -v gitleaks >/dev/null 2>&1; then
  ok gitleaks
elif [ "$install" -eq 1 ] && install_gitleaks && command -v gitleaks >/dev/null 2>&1; then
  ok "gitleaks installed ($(gitleaks version 2>/dev/null))"
else
  fail "gitleaks missing (required: the pre-commit hook needs it)"; hint gitleaks
fi
for t in gh claude shellcheck; do
  if command -v "$t" >/dev/null 2>&1; then ok "$t"; else warn "$t missing (recommended)"; hint "$t"; fi
done
if [ "$os" = gitbash ]; then
  warn "Git Bash works, but WSL2 is the better choice on Windows."
fi

# --- Git identity -------------------------------------------------------------
echo "Git:"
git_name=$(git config user.name || true)
git_email=$(git config user.email || true)
if [ -z "$git_name" ] && [ -n "$name_arg" ]; then git_name=$name_arg; git config --global user.name "$git_name"; fi
if [ -z "$git_email" ] && [ -n "$email_arg" ]; then git_email=$email_arg; git config --global user.email "$git_email"; fi
if { [ -z "$git_name" ] || [ -z "$git_email" ]; } && [ -t 0 ]; then
  echo "  git does not know who you are yet. This sets it for your user (git config --global)."
  while [ -z "$git_name" ]; do
    printf '  Your full name (shown on commits): '
    read -r git_name
  done
  git config --global user.name "$git_name"
  while ! printf '%s' "$git_email" | grep -Eq '^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$'; do
    printf '  Your email (for commits): '
    read -r git_email
  done
  git config --global user.email "$git_email"
fi
if [ -n "$git_name" ] && [ -n "$git_email" ]; then
  ok "identity: $git_name <$git_email>"
else
  fail "git user.name/user.email not set. Run this script in a terminal, or pass --git-name and --git-email"
fi

# Line endings come from .gitattributes, so stop git from converting them as well.
git config core.autocrlf false
ok "core.autocrlf=false (line endings come from .gitattributes)"

# Can git reach origin without a terminal prompt? /start and /handoff need fetch and push.
# GIT_TERMINAL_PROMPT=0 makes git fail fast instead of asking for a username.
if git remote get-url origin >/dev/null 2>&1; then
  if GIT_TERMINAL_PROMPT=0 git ls-remote --exit-code origin HEAD >/dev/null 2>&1; then
    ok "git can reach origin"
  else
    warn "git cannot reach origin (no credentials, or offline). /start and /handoff need it."
    echo "         gh auth login && gh auth setup-git   (then run bootstrap again)"
  fi
fi

# --- Handle -----------------------------------------------------------------
handle=$(git config team.handle || true)
if [ -n "$handle_arg" ]; then handle=$handle_arg; fi
if [ -z "$handle" ] && [ -t 0 ]; then
  printf '  Your team handle (short, lowercase, e.g. szazo): '
  read -r handle
fi
if printf '%s' "$handle" | grep -Eq '^[a-z0-9][a-z0-9-]*$'; then
  git config team.handle "$handle"
  ok "team.handle=$handle (repo-local git config)"
else
  fail "no valid handle (lowercase letters, digits, dashes). Re-run with --handle <handle>"
  handle=""
fi

# --- Hooks ------------------------------------------------------------------
chmod +x setup/hooks/* 2>/dev/null || true
git config core.hooksPath setup/hooks
ok "core.hooksPath=setup/hooks (gitleaks pre-commit)"

# --- .env -------------------------------------------------------------------
if [ -f .env ]; then
  ok ".env exists"
elif [ -f .env.example ]; then
  cp .env.example .env
  ok ".env created from .env.example (fill in what you need)"
fi

# --- Team files -------------------------------------------------------------
if [ -n "$handle" ]; then
  if [ -f "team/status/$handle.md" ]; then
    ok "team/status/$handle.md exists"
  else
    warn "you are not in team/ yet. See docs/onboarding/first-day.md, step 6"
  fi
fi

echo
if [ "$problems" -eq 0 ]; then
  echo "bootstrap: done. Start Claude here and run /start."
else
  echo "bootstrap: $problems problem(s). Fix them and run this script again."
  exit 1
fi
