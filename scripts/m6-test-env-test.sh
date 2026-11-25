#!/usr/bin/env bash
# Tests for scripts/m6-test-env.sh.
#
#   bash scripts/m6-test-env-test.sh
#   M6_TEST_ENV_BIN=path/to/copy.sh bash scripts/m6-test-env-test.sh
#
# M6_TEST_ENV_BIN names the script under test, default scripts/m6-test-env.sh.
# Pointing it at a deliberately broken copy shows which case catches which
# fault.
#
# Every case runs the script in a fresh shell (bash, and zsh when it is on PATH)
# with HOME set to a folder under a mktemp -d folder (empty in the case that
# tests an empty HOME), never the real home.
# XDG_CONFIG_HOME, XDG_STATE_HOME, OPENCODE_API_KEY and
# KIRSCH_OPENCODE_API_KEY are removed from the shell's environment first, and so
# is M6_TEST_ENV_BIN (the m6_done case counts variables that start with M6_), so
# a case sees only what it sets itself. Expected values are written out here, not
# produced by the script under test.
#
# Runs from the repository root, because the script finds the kirsch folder with
# git rev-parse from the current folder. Prints PASS or FAIL per case, and a SKIP
# line that states its reason for each case it does not run, then one line with
# the passed, failed and skipped counts. Exits non-zero if any case fails, or if
# no case ran. At the end it deletes the mktemp -d folder it made, with rm -rf,
# after checking the name.

# The snippets passed to run_in are single-quoted on purpose: they expand in the
# shell under test, not here.
# shellcheck disable=SC2016
set -uo pipefail

cd "$(dirname "$0")/.." || exit 1
BIN="${M6_TEST_ENV_BIN:-scripts/m6-test-env.sh}"
REPO=$(git rev-parse --show-toplevel)

TMP=$(mktemp -d "${TMPDIR:-/tmp}/m6-env-test.XXXXXX") || { echo "FAIL could not make a temp folder"; exit 1; }
TMP="${TMP%/}"
cleanup() {
  case "$TMP" in
    */m6-env-test.*) rm -rf -- "$TMP" ;;
  esac
}
trap cleanup EXIT

passed=0
failed=0
skipped=0
detail=""
n=0

# Note one problem with the current case.   $1 message
bad() { detail="$detail    $1"$'\n'; }

# Record the current case, using the problems noted by bad, then reset.
#   $1 case name
finish() {
  if [ -z "$detail" ]; then
    echo "PASS $1"
    passed=$((passed + 1))
  else
    echo "FAIL $1"
    printf '%s' "$detail"
    failed=$((failed + 1))
  fi
  detail=""
}

# Make a fresh HOME folder for one case and set h to its path. It sets a
# variable instead of printing, because a command substitution would lose the
# counter.
new_home() {
  n=$((n + 1))
  h="$TMP/h$n"
  mkdir "$h" || { echo "FAIL could not make $h"; exit 1; }
}

# Run a shell snippet in the given shell with HOME set and the variables listed
# in the header removed. The script path is in $SCRIPT. Prints the snippet's
# output (stdout and stderr together). The snippet's own exit status is lost.
#   $1 shell  $2 HOME  $3 snippet
run_in() {
  env -u XDG_CONFIG_HOME -u XDG_STATE_HOME -u OPENCODE_API_KEY -u KIRSCH_OPENCODE_API_KEY -u M6_TEST_ENV_BIN \
    HOME="$2" SCRIPT="$BIN" "$1" -c "$3" 2>&1
}

# The exact base config text the checklist writes.
want_config() { printf '[session]\nstorage_dir = "~/kirsch-m6-test/data"\n'; }

# Assert that stdout of the run contains the line.   $1 output  $2 line
has_line() { grep -qxF -- "$2" <<<"$1"; }

# Assert that the output contains the text anywhere.   $1 output  $2 text
has_text() { grep -qF -- "$2" <<<"$1"; }

# Absolute path of the script under test, for the case that runs from outside
# the repository. BIN is relative to the repository root unless it is absolute.
case "$BIN" in
  /*) ABS_BIN="$BIN" ;;
  *) ABS_BIN="$REPO/$BIN" ;;
esac

# Folders of symlinks to the external programs the script needs, for the
# missing-tool case: TOOLS_ALL holds all of them, TOOLS_NOGREP all but grep.
TOOLS_ALL="$TMP/tools-all"
TOOLS_NOGREP="$TMP/tools-nogrep"
mkdir "$TOOLS_ALL" "$TOOLS_NOGREP" || { echo "FAIL could not make the tool folders"; exit 1; }
for tool in git mkdir rm grep printenv; do
  src=$(command -v "$tool") || { echo "FAIL $tool is not on PATH"; exit 1; }
  ln -s "$src" "$TOOLS_ALL/$tool"
  [ "$tool" = grep ] || ln -s "$src" "$TOOLS_NOGREP/$tool"
done

SHELLS="bash"
if command -v zsh >/dev/null 2>&1; then SHELLS="bash zsh"; else echo "SKIP zsh cases (zsh is not on PATH)"; skipped=$((skipped + 1)); fi

for sh in $SHELLS; do
  # Fresh setup: layout, marker, base config, git repo, README, exports.
  new_home; t="$h/kirsch-m6-test"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT"; echo "rc=$?"; echo "XCH=${XDG_CONFIG_HOME-unset}"; echo "XST=${XDG_STATE_HOME-unset}"; echo "KB=${KIRSCH_BIN-unset}"')
  has_line "$out" "Ready." || bad "no Ready. line: $out"
  has_line "$out" "rc=0" || bad "source did not return 0"
  for d in config/kirsch data state repo; do [ -d "$t/$d" ] || bad "missing folder $d"; done
  [ -f "$t/.kirsch-m6-test" ] || bad "missing marker file"
  [ -e "$t/repo/.git" ] || bad "repo is not a git repository"
  [ -f "$t/repo/README.md" ] || bad "repo has no README.md"
  cmp -s "$t/config/kirsch/config.toml" <(want_config) || bad "config.toml text differs from the base config"
  has_line "$out" "XCH=$t/config" || bad "XDG_CONFIG_HOME not exported as expected"
  has_line "$out" "XST=$t/state" || bad "XDG_STATE_HOME not exported as expected"
  has_line "$out" "KB=$REPO/bin/kirsch" || bad "KIRSCH_BIN not exported as expected"
  finish "$sh: fresh setup makes the layout, marker, base config, repo and exports"

  # A models.toml is deleted and said so; a neighbouring file stays (control
  # that the deletion is aimed at models.toml).
  new_home; t="$h/kirsch-m6-test"
  run_in "$sh" "$h" 'source "$SCRIPT"' >/dev/null
  echo 'x' > "$t/config/kirsch/models.toml"
  echo 'x' > "$t/config/kirsch/neighbour.toml"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT"')
  [ ! -e "$t/config/kirsch/models.toml" ] || bad "models.toml was not removed"
  [ -f "$t/config/kirsch/neighbour.toml" ] || bad "a neighbouring file was removed"
  has_text "$out" "Deleted $t/config/kirsch/models.toml" || bad "removal not announced: $out"
  finish "$sh: an existing models.toml is deleted and announced, a neighbour stays"

  # Re-source rewrites a changed config.toml and says so.
  new_home; t="$h/kirsch-m6-test"
  run_in "$sh" "$h" 'source "$SCRIPT"' >/dev/null
  echo 'junk' > "$t/config/kirsch/config.toml"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT"')
  cmp -s "$t/config/kirsch/config.toml" <(want_config) || bad "config.toml was not rewritten to the base config"
  has_text "$out" "Replacing the existing $t/config/kirsch/config.toml" || bad "rewrite not announced: $out"
  finish "$sh: sourcing again rewrites a changed config.toml and says so"

  # A folder without the marker is refused and left alone. The control is the
  # fresh-setup case above, which does make the layout in an empty home.
  new_home; t="$h/kirsch-m6-test"
  mkdir "$t" && echo 'mine' > "$t/someone.txt"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT"; echo "rc=$?"; echo "XCH=${XDG_CONFIG_HOME-unset}"; echo "XST=${XDG_STATE_HOME-unset}"; echo "KB=${KIRSCH_BIN-unset}"')
  has_text "$out" "Not ready:" || bad "no Not ready: line: $out"
  has_line "$out" "Ready." && bad "printed Ready."
  has_line "$out" "rc=1" || bad "source did not return 1"
  # shellcheck disable=SC2012
  [ "$(ls -A "$t")" = "someone.txt" ] || bad "folder contents changed: $(ls -A "$t" | tr '\n' ' ')"
  [ "$(cat "$t/someone.txt")" = "mine" ] || bad "someone.txt changed"
  has_line "$out" "XCH=unset" || bad "XDG_CONFIG_HOME was set"
  has_line "$out" "XST=unset" || bad "XDG_STATE_HOME was set"
  has_line "$out" "KB=unset" || bad "KIRSCH_BIN was set"
  finish "$sh: a folder without the marker gives Not ready: and nothing is created or changed"

  # Running it as a program prints the message, exits non-zero, makes nothing.
  new_home
  out=$(env HOME="$h" "$sh" "$BIN" 2>&1); rc=$?
  has_text "$out" "must be sourced" || bad "no must-be-sourced message: $out"
  [ "$rc" -ne 0 ] || bad "exit status was 0"
  [ ! -e "$h/kirsch-m6-test" ] || bad "a test folder was made"
  finish "$sh: running it as a program prints the must-be-sourced message and exits non-zero"

  # m6_done restores a set XDG_CONFIG_HOME, an empty-but-set XDG_STATE_HOME,
  # unsets KIRSCH_BIN, the M6_* variables and the functions, and prints the
  # delete line without running it.
  new_home; t="$h/kirsch-m6-test"
  # The absence checks below are paired with a presence check made just before
  # m6_done, so "0 variables, function gone" cannot come from a setup that never
  # made them.
  out=$(run_in "$sh" "$h" 'export XDG_CONFIG_HOME=/orig/cfg XDG_STATE_HOME=; source "$SCRIPT" >/dev/null; echo "M6VARS_BEFORE=$(set | grep -c "^M6_")"; type m6_check >/dev/null 2>&1 && echo "FN_BEFORE=defined" || echo "FN_BEFORE=gone"; m6_done; echo "XCH=${XDG_CONFIG_HOME-unset}"; echo "XST=${XDG_STATE_HOME-unset}"; echo "KB=${KIRSCH_BIN-unset}"; echo "M6VARS=$(set | grep -c "^M6_")"; type m6_check >/dev/null 2>&1 && echo "FN=defined" || echo "FN=gone"')
  has_line "$out" "M6VARS_BEFORE=0" && bad "no M6_ variables existed before m6_done: $out"
  has_text "$out" "M6VARS_BEFORE=" || bad "M6_ count before m6_done missing: $out"
  has_line "$out" "FN_BEFORE=defined" || bad "m6_check was not a function before m6_done: $out"
  has_line "$out" "XCH=/orig/cfg" || bad "XDG_CONFIG_HOME not restored: $out"
  has_line "$out" "XST=" || bad "empty XDG_STATE_HOME not restored as set-but-empty: $out"
  has_line "$out" "KB=unset" || bad "KIRSCH_BIN still set"
  has_line "$out" "M6VARS=0" || bad "M6_ variables remain"
  has_line "$out" "FN=gone" || bad "functions remain"
  has_line "$out" "rm -rf -- $t" || bad "delete line not printed: $out"
  [ -d "$t" ] || bad "m6_done deleted the test folder"
  finish "$sh: m6_done restores set XDG variables, unsets its own, prints the delete line"

  # m6_done leaves XDG variables unset when they were unset before.
  new_home
  out=$(run_in "$sh" "$h" 'source "$SCRIPT" >/dev/null; m6_done >/dev/null; echo "XCH=${XDG_CONFIG_HOME-unset}"; echo "XST=${XDG_STATE_HOME-unset}"')
  has_line "$out" "XCH=unset" || bad "XDG_CONFIG_HOME not unset: $out"
  has_line "$out" "XST=unset" || bad "XDG_STATE_HOME not unset: $out"
  finish "$sh: m6_done unsets XDG variables that were unset before sourcing"

  # m6_done's else-branch message, checked by the cases below. A second m6_done
  # call is not possible (the first removes the functions), so (a) unsets M6_DIR,
  # which is what a second call would have found. The with-folder case above
  # ("restores set XDG variables ... prints the delete line") is the control: the
  # same m6_done prints the delete line there and the else message here.
  # (a) no folder recorded: M6_DIR is unset before m6_done runs.
  new_home
  out=$(run_in "$sh" "$h" 'source "$SCRIPT" >/dev/null; unset M6_DIR; m6_done')
  has_line "$out" "No delete line to print: this terminal has no test folder recorded, or the recorded one is gone." || bad "no else message with no folder recorded: $out"
  has_text "$out" "rm -rf --" && bad "a delete line was printed with no folder recorded: $out"
  finish "$sh: m6_done with no folder recorded prints the else message and no delete line"

  # (c) no folder recorded because the source was refused: the folder exists
  # without the marker, so setup stops before it records M6_DIR. The "Not ready:"
  # line shows the source really was refused.
  new_home; t="$h/kirsch-m6-test"
  mkdir "$t"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT"; m6_done')
  has_text "$out" "Not ready:" || bad "the source was not refused: $out"
  has_line "$out" "No delete line to print: this terminal has no test folder recorded, or the recorded one is gone." || bad "no else message after a refused source: $out"
  has_text "$out" "rm -rf --" && bad "a delete line was printed after a refused source: $out"
  finish "$sh: m6_done after a refused source prints the else message and no delete line"

  # (b) recorded folder gone.
  new_home; t="$h/kirsch-m6-test"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT" >/dev/null; [ -d "$M6_DIR" ] && echo "DIR_BEFORE=present"; rm -rf -- "$M6_DIR"; m6_done')
  has_line "$out" "DIR_BEFORE=present" || bad "the test folder was not there before removal: $out"
  has_line "$out" "No delete line to print: this terminal has no test folder recorded, or the recorded one is gone." || bad "no else message with the folder gone: $out"
  has_text "$out" "rm -rf -- $t" && bad "a delete line was printed for a folder that is gone: $out"
  finish "$sh: m6_done with the recorded folder gone prints the else message and no delete line"

  # An exported key is still there, unchanged, after sourcing and after m6_done.
  new_home
  out=$(run_in "$sh" "$h" 'export OPENCODE_API_KEY=keep-me-1 KIRSCH_OPENCODE_API_KEY=keep-me-2; source "$SCRIPT" >/dev/null; echo "A=${OPENCODE_API_KEY-unset} ${KIRSCH_OPENCODE_API_KEY-unset}"; m6_done >/dev/null; echo "B=${OPENCODE_API_KEY-unset} ${KIRSCH_OPENCODE_API_KEY-unset}"')
  has_line "$out" "A=keep-me-1 keep-me-2" || bad "keys changed by sourcing: $out"
  has_line "$out" "B=keep-me-1 keep-me-2" || bad "keys changed by m6_done: $out"
  finish "$sh: API key variables set before sourcing are unchanged after sourcing and after m6_done"

  # The summary names the variable and never prints the value; with no key the
  # control line says not set. m6_check prints the same summary.
  new_home
  out=$(run_in "$sh" "$h" 'export OPENCODE_API_KEY=secret-val-xyz; source "$SCRIPT"; m6_check')
  has_text "$out" "set in: OPENCODE_API_KEY (value not shown)" || bad "key name not shown: $out"
  has_text "$out" "secret-val-xyz" && bad "the key value was printed"
  new_home
  out=$(run_in "$sh" "$h" 'source "$SCRIPT"')
  has_text "$out" "OpenCode key:   not set." || bad "no-key summary line missing: $out"
  has_text "$out" "set in:" && bad "claimed a key was set when none was"
  finish "$sh: summary shows the key variable name, never its value, and says not set when none is"

  # m6_check passes after setup and fails when the repo loses .git (the check
  # must be able to fail).
  new_home; t="$h/kirsch-m6-test"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT" >/dev/null; m6_check; echo "rc1=$?"; mv "$HOME/kirsch-m6-test/repo/.git" "$HOME/kirsch-m6-test/repo/.git-gone"; m6_check; echo "rc2=$?"')
  has_line "$out" "rc1=0" || bad "m6_check failed on a good setup: $out"
  has_line "$out" "rc2=1" || bad "m6_check passed with .git missing: $out"
  has_text "$out" "Not ready: $t/repo is not a Git repository" || bad "no Not ready: line for the missing .git: $out"
  finish "$sh: m6_check passes on a good setup and fails when repo/.git is gone"

  # m6_check fails when config.toml loses its storage_dir line. Control: rc1 is
  # a pass on the same setup before the line is removed.
  new_home; t="$h/kirsch-m6-test"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT" >/dev/null; m6_check >/dev/null; echo "rc1=$?"; printf "[session]\n" > "$HOME/kirsch-m6-test/config/kirsch/config.toml"; m6_check; echo "rc2=$?"')
  has_line "$out" "rc1=0" || bad "m6_check failed on a good setup: $out"
  has_line "$out" "rc2=1" || bad "m6_check passed with the storage_dir line removed: $out"
  has_text "$out" "lost its storage_dir line" || bad "no storage_dir message: $out"
  finish "$sh: m6_check fails when config.toml loses its storage_dir line"

  # m6_check fails when XDG_CONFIG_HOME points somewhere else. Control: rc1.
  new_home
  out=$(run_in "$sh" "$h" 'source "$SCRIPT" >/dev/null; m6_check >/dev/null; echo "rc1=$?"; export XDG_CONFIG_HOME=/elsewhere/cfg; m6_check; echo "rc2=$?"')
  has_line "$out" "rc1=0" || bad "m6_check failed on a good setup: $out"
  has_line "$out" "rc2=1" || bad "m6_check passed with XDG_CONFIG_HOME elsewhere: $out"
  has_text "$out" "this terminal is not set up for testing" || bad "no not-set-up message: $out"
  finish "$sh: m6_check fails when XDG_CONFIG_HOME points outside the test folder"

  # An empty HOME is refused with its own message and nothing is made. The
  # specific message is asserted because other refusals also print Not ready:.
  # The control is the fresh-setup case above.
  # Hazard: if the HOME guard (the -z "$HOME" test in _m6_setup) regressed, the
  # script would build its folder, marker and repo at /kirsch-m6-test, outside
  # the temp folder, where cleanup does not reach. So the case runs only when
  # that path is absent and / is not writable; otherwise it is skipped and
  # counted. An existing /kirsch-m6-test matters because the final check below
  # could not tell what this run made there from what was already there, and
  # a writable / matters because the regressed script would then really build
  # outside the temp folder.
  if [ -e /kirsch-m6-test ] || [ -w / ]; then
    echo "SKIP $sh: an empty HOME case (/kirsch-m6-test exists or / is writable)"
    skipped=$((skipped + 1))
  else
    new_home
    out=$(run_in "$sh" "" 'source "$SCRIPT"; echo "rc=$?"; echo "XCH=${XDG_CONFIG_HOME-unset}"; echo "KB=${KIRSCH_BIN-unset}"')
    has_text "$out" "Not ready: HOME is empty" || bad "no HOME-is-empty message: $out"
    has_line "$out" "Ready." && bad "printed Ready."
    has_line "$out" "rc=1" || bad "source did not return 1"
    has_line "$out" "XCH=unset" || bad "XDG_CONFIG_HOME was set"
    has_line "$out" "KB=unset" || bad "KIRSCH_BIN was set"
    [ ! -e "/kirsch-m6-test" ] || bad "a test folder was made at the filesystem root"
    # Control for the checks above. This case only runs when / is not writable,
    # so the root check cannot fail here (a regressed guard would be stopped by
    # mkdir, not caught by it); the "HOME is empty" message is what tells a
    # working guard from a missing one. This copy has the guard turned off: it
    # must differ from the script under test, must not print that message, and
    # must fail later, at mkdir.
    nog="$TMP/noguard-$n.sh"
    sed 's/\[ -z "\$HOME" \]/false/' "$BIN" > "$nog"
    if cmp -s "$BIN" "$nog"; then
      bad "the guard-less copy is identical to the script under test"
    else
      mut=$(run_in "$sh" "" "cd '$REPO' && source '$nog'; echo \"rc=\$?\"")
      has_text "$mut" "Not ready: HOME is empty" && bad "the guard-less copy still printed the HOME-is-empty message: $mut"
      has_text "$mut" "could not make the test folders" || bad "the guard-less copy did not reach the mkdir failure: $mut"
    fi
    finish "$sh: an empty HOME gives Not ready: and nothing is created"
  fi

  # Sourcing from a folder outside any repository (script path absolute, repo
  # search capped at $TMP) fails at git rev-parse. Control: the fresh-setup case
  # above is the same script run from inside the repository.
  new_home; mkdir "$h/outside"
  out=$(run_in "$sh" "$h" "export GIT_CEILING_DIRECTORIES='$TMP'; cd '$h/outside' && source '$ABS_BIN'; echo \"rc=\$?\"")
  has_text "$out" "Not ready: git could not find the kirsch folder" || bad "no git-failure message: $out"
  has_line "$out" "rc=1" || bad "source did not return 1: $out"
  [ ! -e "$h/kirsch-m6-test" ] || bad "a test folder was made"
  finish "$sh: sourcing outside a repository gives Not ready: and nothing is created"

  # A dangling symlink at the test folder path is refused like an unmarked
  # folder. The message is asserted because mkdir -p failing on the symlink
  # would also print Not ready:.
  new_home; t="$h/kirsch-m6-test"
  ln -s "$h/nowhere" "$t"
  out=$(run_in "$sh" "$h" 'source "$SCRIPT"; echo "rc=$?"')
  has_text "$out" "already exists and has no .kirsch-m6-test marker" || bad "no marker refusal: $out"
  has_line "$out" "rc=1" || bad "source did not return 1: $out"
  [ -L "$t" ] || bad "the symlink was removed or replaced"
  [ ! -e "$h/nowhere" ] || bad "the symlink target was made"
  finish "$sh: a dangling symlink at the test folder path gives Not ready: and is left alone"

  # A HOME containing a space works end to end, and the delete line quotes it.
  new_home; mkdir "$h/a b"; t="$h/a b/kirsch-m6-test"
  out=$(run_in "$sh" "$h/a b" 'source "$SCRIPT"; echo "rc=$?"; echo "XCH=${XDG_CONFIG_HOME-unset}"; m6_done')
  has_line "$out" "rc=0" || bad "source did not return 0: $out"
  has_line "$out" "XCH=$t/config" || bad "XDG_CONFIG_HOME not exported as expected: $out"
  [ -f "$t/.kirsch-m6-test" ] || bad "missing marker file"
  [ -f "$t/config/kirsch/config.toml" ] || bad "missing config.toml"
  has_line "$out" "rm -rf -- $h/a\\ b/kirsch-m6-test" || bad "delete line not quoted: $out"
  finish "$sh: a HOME containing a space sets up and m6_done quotes the delete line"

  # A required tool missing from PATH is named. PATH is narrowed inside the
  # shell, after it has started, so the shell itself is still found. Control:
  # the same narrow folder with grep added is Ready.
  new_home
  out=$(run_in "$sh" "$h" "PATH='$TOOLS_NOGREP'; source \"\$SCRIPT\"; echo \"rc=\$?\"")
  has_text "$out" "Not ready: grep was not found" || bad "grep not named: $out"
  has_line "$out" "rc=1" || bad "source did not return 1: $out"
  [ ! -e "$h/kirsch-m6-test" ] || bad "a test folder was made"
  new_home
  out=$(run_in "$sh" "$h" "PATH='$TOOLS_ALL'; source \"\$SCRIPT\"; echo \"rc=\$?\"")
  has_line "$out" "Ready." || bad "control did not reach Ready.: $out"
  finish "$sh: a missing required tool is named in Not ready: and nothing is created"
done

# A run that executed no cases proves nothing.
if [ "$((passed + failed))" -eq 0 ]; then
  echo "FAIL no cases ran"
  exit 1
fi

echo "$passed passed, $failed failed, $skipped skipped"
[ "$failed" -eq 0 ]
