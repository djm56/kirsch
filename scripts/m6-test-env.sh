# shellcheck shell=bash
# One-line setup for the Milestone 6 Sprint 1 manual tests. SOURCE it, do not run it.
#
# Use, from the kirsch folder, in zsh or bash:
#   source scripts/m6-test-env.sh
#
# Supported shells: zsh and bash only. Any other shell has neither ZSH_VERSION
# nor BASH_VERSION, so the sourced-or-run check below takes the "run" path: it
# prints the "must be sourced" message and calls exit 1, which would end that
# shell if the file was sourced there.
#
# It prints "Ready." and a short summary, or "Not ready:" and what to do.
# Then use these in the same terminal:
#   m6_check   re-run the checks (after a break, or after editing the test files)
#   m6_done    forget the test setup and print the line that deletes its folder
#
# What it does: makes $HOME/kirsch-m6-test with config/kirsch, data, state and
# repo folders inside it; makes repo a Git repository with a README.md; writes
# $HOME/kirsch-m6-test/config/kirsch/config.toml with the base config
# from "m6-d1 setup (run once)" in plan/testing/manual/milestone-6.md; deletes
# config/kirsch/models.toml if it is there; writes a marker file,
# $HOME/kirsch-m6-test/.kirsch-m6-test, when it makes the folder; points
# XDG_CONFIG_HOME at the config folder and XDG_STATE_HOME at the state folder;
# and exports KIRSCH_BIN as the bin/kirsch path inside the kirsch folder, which
# it finds with git rev-parse. If bin/kirsch does not exist yet it warns and
# says to run npm run build; that does not stop the setup.
#
# It follows "m6-d1 setup (run once)" and the "Execution context" paragraph of
# m6-d2 in plan/testing/manual/milestone-6.md. Where it differs from them:
#   - It sets XDG_STATE_HOME from the start; the checklist adds it at m6-d2
#     step 5.
#   - It creates the state folder, writes the marker file, and exports
#     KIRSCH_BIN.
#   - It does not cd. Each checklist step does its own cd into the repo folder.
#
# A folder at $HOME/kirsch-m6-test without the marker file is not touched: the
# script prints "Not ready:" and changes nothing, because the folder may be
# someone else's. A folder with the marker is reused, so sourcing again is
# safe; config.toml is rewritten each time and the script says so when it
# replaces an existing file.
#
# API keys: this script does not unset or change any API key variable. The
# m6-d1 step 5 test needs your OpenCode key, set in this terminal as
# KIRSCH_OPENCODE_API_KEY or OPENCODE_API_KEY. The summary names which of those
# two is exported; it never prints a value.
#
# XDG variables: the first time this file is sourced in a terminal, it saves
# whether XDG_CONFIG_HOME and XDG_STATE_HOME were set, and their values.
# m6_done puts them back as they were, and leaves them unset if they were unset.
#
# Variables it sets: XDG_CONFIG_HOME, XDG_STATE_HOME and KIRSCH_BIN (exported),
# and its own bookkeeping, named M6_*. m6_done unsets the M6_* variables and
# KIRSCH_BIN, and puts XDG_CONFIG_HOME and XDG_STATE_HOME back.
#
# Child shells: the test XDG values stay exported until m6_done runs, so a shell
# started from this terminal while the setup is active inherits them. Source
# this file only in a fresh terminal, or run m6_done first. Why: the M6_*
# variables are not exported, so a child shell has the test XDG values but no
# saved originals; sourcing there saves the test values as the originals, and
# its m6_done then restores the test values instead of the real ones.
#
# What it does not do: no network, no build, no deletion of a folder.
# It deletes models.toml with rm -f. m6_done only prints the delete line for
# the test folder; running it is the operator's call.
#
# This file is sourced, so it never calls exit while sourced and never sets
# errexit or nounset: either would close or break the operator's terminal.
# The exception is the run-as-a-program path at the bottom, which does call exit.

# _m6_need: check that each external program this file runs is on PATH (the
# names in the loop below). Print nothing and return 0 when all are found;
# otherwise print one "Not ready: <tool> was not found. ..." line naming the
# first one missing, and return 1. Shell builtins are not checked.
_m6_need() {
  local t
  for t in git mkdir rm grep printenv; do
    command -v "$t" >/dev/null 2>&1 || {
      printf '%s\n' "Not ready: $t was not found. Install it or put it on your PATH, then type: source scripts/m6-test-env.sh"
      return 1
    }
  done
  return 0
}

# _m6_base_config: print the base config.toml text, byte for byte, as the
# checklist's setup block writes it. The path keeps its ~ unexpanded, as in the
# checklist.
_m6_base_config() {
  printf '[session]\nstorage_dir = "~/kirsch-m6-test/data"\n'
}

# _m6_keys: print the names, separated by spaces, of the two OpenCode key
# variables that are exported in this terminal (including one exported as the
# empty string); print nothing when neither is. printenv sees exported
# variables only, which is also all a program started from this terminal sees.
# It never prints a value.
_m6_keys() {
  local n found=""
  for n in KIRSCH_OPENCODE_API_KEY OPENCODE_API_KEY; do
    if printenv "$n" >/dev/null 2>&1; then found="$found $n"; fi
  done
  printf '%s' "${found# }"
}

# _m6_checks: run the checks. Print nothing and return 0 when all pass;
# otherwise print one "Not ready: ..." line with what to do, and return 1.
# Checks: M6_DIR is set and has the marker file; XDG_CONFIG_HOME and
# XDG_STATE_HOME point into it; the config, data, state and repo folders exist;
# repo has .git; config.toml exists and keeps the storage_dir line under the
# test folder. models.toml is not checked, because the test steps create it.
_m6_checks() {
  local fix="Type: source scripts/m6-test-env.sh" d="$M6_DIR" want
  _m6_need || return 1
  if [ -z "$d" ] || [ "$XDG_CONFIG_HOME" != "$d/config" ] || [ "$XDG_STATE_HOME" != "$d/state" ]; then
    echo "Not ready: this terminal is not set up for testing. $fix"
    return 1
  fi
  if [ ! -f "$d/.kirsch-m6-test" ]; then
    echo "Not ready: the marker file $d/.kirsch-m6-test is missing. $fix"
    return 1
  fi
  if [ ! -d "$d/config/kirsch" ] || [ ! -d "$d/data" ] || [ ! -d "$d/state" ] || [ ! -d "$d/repo" ]; then
    echo "Not ready: a test folder is missing. $fix"
    return 1
  fi
  if [ ! -e "$d/repo/.git" ]; then
    echo "Not ready: $d/repo is not a Git repository. $fix"
    return 1
  fi
  want='storage_dir = "~/kirsch-m6-test/data"'
  if [ ! -f "$d/config/kirsch/config.toml" ] || ! grep -qxF "$want" "$d/config/kirsch/config.toml"; then
    echo "Not ready: config.toml is missing or lost its storage_dir line, so saved sessions might go to your real folder. $fix to rewrite it."
    return 1
  fi
  return 0
}

# _m6_summary: print the paths, KIRSCH_BIN with a warning when it does not
# exist yet, and the OpenCode key variable names that are set (never values).
_m6_summary() {
  local keys
  keys=$(_m6_keys)
  printf '%s\n' "  Test folder:    $M6_DIR"
  printf '%s\n' "  Test project:   $M6_DIR/repo  (a practice Git repository)"
  printf '%s\n' "  Settings:       $XDG_CONFIG_HOME/kirsch/config.toml"
  printf '%s\n' "  Sessions:       $M6_DIR/data"
  printf '%s\n' "  kirsch:         $KIRSCH_BIN"
  if [ ! -e "$KIRSCH_BIN" ]; then
    echo "  Warning: $KIRSCH_BIN does not exist yet. From the kirsch folder, run: npm run build"
  fi
  if [ -n "$keys" ]; then
    printf '%s\n' "  OpenCode key:   set in: $keys (value not shown)"
  else
    echo "  OpenCode key:   not set. m6-d1 step 5 needs KIRSCH_OPENCODE_API_KEY or OPENCODE_API_KEY exported."
  fi
  echo "Opened a new terminal window? Source this file again there."
  echo "When you have finished testing, type: m6_done"
}

# m6_check: re-run the checks. Print Ready. and the summary and return 0, or
# print the "Not ready: ..." line and return 1.
m6_check() {
  local out
  out=$(_m6_checks) || { printf '%s\n' "$out"; return 1; }
  echo "Ready."
  _m6_summary
}

# m6_done: put XDG_CONFIG_HOME and XDG_STATE_HOME back as they were if they were
# saved (unset if they were unset); if not saved, leave them alone. Unset
# KIRSCH_BIN and the M6_* variables, print the line that deletes the test
# folder (when one is recorded and it is on disk), then remove the functions
# this file defined. Deletes nothing itself. API key variables are left as they
# are.
m6_done() {
  local d="$M6_DIR"
  if [ -n "$M6_XDG_SAVED" ]; then
    if [ "$M6_ORIG_XDG_CONFIG_SET" = 1 ]; then export XDG_CONFIG_HOME="$M6_ORIG_XDG_CONFIG_HOME"; else unset XDG_CONFIG_HOME; fi
    if [ "$M6_ORIG_XDG_STATE_SET" = 1 ]; then export XDG_STATE_HOME="$M6_ORIG_XDG_STATE_HOME"; else unset XDG_STATE_HOME; fi
  fi
  unset KIRSCH_BIN M6_DIR M6_XDG_SAVED M6_ORIG_XDG_CONFIG_HOME M6_ORIG_XDG_CONFIG_SET M6_ORIG_XDG_STATE_HOME M6_ORIG_XDG_STATE_SET
  echo "Test setup forgotten in this terminal."
  if [ -n "$d" ] && [ -d "$d" ]; then
    echo "The test folder is still on disk. To delete it, paste this line (nothing here deletes it for you):"
    printf 'rm -rf -- %q\n' "$d"
  else
    echo "No delete line to print: this terminal has no test folder recorded, or the recorded one is gone."
  fi
  unset -f _m6_need _m6_base_config _m6_keys _m6_checks _m6_summary m6_check m6_done
}

# _m6_setup: the work of sourcing the file. Return 0 when ready, 1 when not.
# Refuses (Not ready:, nothing changed) when HOME is empty or when the test
# folder exists without its marker file.
_m6_setup() {
  local root d marker
  _m6_need || return 1
  root=$(git rev-parse --show-toplevel) || {
    printf '%s\n' "Not ready: git could not find the kirsch folder from here; its message is above. Run this from inside the kirsch folder, then type: source scripts/m6-test-env.sh"
    return 1
  }
  if [ ! -f "$root/scripts/m6-test-env.sh" ]; then
    printf '%s\n' "Not ready: $root is a Git folder but has no scripts/m6-test-env.sh. Run this from inside the kirsch folder, then type: source scripts/m6-test-env.sh"
    return 1
  fi
  if [ -z "$HOME" ]; then
    echo "Not ready: HOME is empty, so there is nowhere to make the test folder."
    return 1
  fi
  d="${HOME%/}/kirsch-m6-test"
  marker="$d/.kirsch-m6-test"

  # -L as well as -e: -e is false for a dangling symlink, so -e alone would let
  # a dangling symlink at the test folder path past this guard.
  if { [ -e "$d" ] || [ -L "$d" ]; } && [ ! -f "$marker" ]; then
    printf '%s\n' "Not ready: $d already exists and has no .kirsch-m6-test marker file, so it may not be a Kirsch test folder. Nothing was changed. Move it or delete it yourself, then type: source scripts/m6-test-env.sh"
    return 1
  fi

  mkdir -p "$d/config/kirsch" "$d/data" "$d/state" "$d/repo" || {
    echo "Not ready: could not make the test folders; the error message is above. Check that your disk has space, then type: source scripts/m6-test-env.sh"
    return 1
  }
  if [ ! -f "$marker" ]; then
    printf '%s\n' "Made by scripts/m6-test-env.sh. Safe to delete." > "$marker" || {
      echo "Not ready: could not write the marker file $marker; the error message is above."
      return 1
    }
  fi

  if [ ! -e "$d/repo/.git" ]; then
    git -C "$d/repo" init -q || {
      echo "Not ready: could not make $d/repo a Git repository; git's message is above. Check that git works (type: git --version), then type: source scripts/m6-test-env.sh"
      return 1
    }
  fi
  if [ ! -f "$d/repo/README.md" ]; then
    printf 'A test folder for Kirsch.\n' > "$d/repo/README.md" || {
      echo "Not ready: could not write $d/repo/README.md; the error message is above."
      return 1
    }
  fi

  if [ -e "$d/config/kirsch/config.toml" ]; then
    echo "Replacing the existing $d/config/kirsch/config.toml with the base config."
  fi
  _m6_base_config > "$d/config/kirsch/config.toml" || {
    echo "Not ready: could not write config.toml; the error message is above. Check that your disk has space, then type: source scripts/m6-test-env.sh"
    return 1
  }
  if [ -e "$d/config/kirsch/models.toml" ]; then
    rm -f "$d/config/kirsch/models.toml" || {
      echo "Not ready: could not delete $d/config/kirsch/models.toml; the error message is above."
      return 1
    }
    echo "Deleted $d/config/kirsch/models.toml."
  fi

  # Not saved yet in this terminal: save whether the XDG variables were set and
  # what they held, for m6_done to restore. ${VAR+1} is 1 only when VAR is set,
  # even to the empty string.
  if [ -z "$M6_XDG_SAVED" ]; then
    M6_ORIG_XDG_CONFIG_SET="${XDG_CONFIG_HOME+1}"; M6_ORIG_XDG_CONFIG_HOME="$XDG_CONFIG_HOME"
    M6_ORIG_XDG_STATE_SET="${XDG_STATE_HOME+1}"; M6_ORIG_XDG_STATE_HOME="$XDG_STATE_HOME"
    M6_XDG_SAVED=1
  fi
  M6_DIR="$d"
  export XDG_CONFIG_HOME="$d/config" XDG_STATE_HOME="$d/state"
  export KIRSCH_BIN="$root/bin/kirsch"

  _m6_checks || return 1
  echo "Ready."
  _m6_summary
}

# Sourced or executed? zsh puts ":file" in ZSH_EVAL_CONTEXT when sourced;
# bash sets BASH_SOURCE[0] to this file, which differs from $0 only when sourced.
# Any other shell leaves _m6_sourced at 0 and takes the exit 1 path below.
_m6_sourced=0
if [ -n "${ZSH_VERSION:-}" ]; then
  case "${ZSH_EVAL_CONTEXT:-}" in *:file*) _m6_sourced=1 ;; esac
elif [ -n "${BASH_VERSION:-}" ]; then
  [ "${BASH_SOURCE[0]:-}" != "$0" ] && _m6_sourced=1
fi
if [ "$_m6_sourced" != 1 ]; then
  echo "This file must be sourced, not run. Type: source scripts/m6-test-env.sh"
  exit 1
fi
unset _m6_sourced

if _m6_setup; then
  unset -f _m6_setup
  return 0 2>/dev/null
else
  unset -f _m6_setup
  return 1 2>/dev/null
fi
