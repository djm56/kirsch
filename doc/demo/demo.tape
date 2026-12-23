# Kirsch demo: start, ask for a small change, approve the patch, run it.
# The model likes to check its work with go version, go build or which go.
# setup.sh allows those in the demo repo, so the patch is the only approval
# card, and the tape waits for "view diff", which only a patch card shows.
# A few seconds after "patch applied" the tape force-quits Kirsch off camera,
# so whatever the model does next can't change the recording.
#
# Render from the repository root (needs vhs, ttyd and Go; setup.sh builds the
# latest release tag, or KIRSCH_DEMO_REF, into /tmp/kirsch-demo-bin):
#   vhs doc/demo/demo.tape
# Writes doc/images/demo.gif (README, Terminal Trove) and doc/images/demo.mp4.
#
# The model key comes from your shell environment, the same variable your
# config names (for the default endpoint, OPENCODE_API_KEY); export it in the
# shell before running vhs. It is never written in this file and never typed
# on screen. `kirsch doctor` says whether it is found.
# The demo runs in /tmp/kirsch-demo (doc/demo/setup.sh), so no home path shows.
# The tape waits for the approval card and for the turn to end, so a slow
# model only makes the recording longer. Check every frame before publishing: no key, no
# home path, no leftover text from an earlier screen.

Output doc/images/demo.gif
Output doc/images/demo.mp4

Require go
Require git

Set Shell "bash"
Set FontSize 16
Set Width 1280
Set Height 760
Set Padding 24
Set Theme "Builtin Dark"
Set TypingSpeed 45ms
Set CursorBlink false

Hide
Type "bash doc/demo/setup.sh && export PATH=/tmp/kirsch-demo-bin:$PATH && cd /tmp/kirsch-demo && export PS1='$ ' && clear"
Enter
Sleep 20s
Show

Type "cat main.go"
Sleep 400ms
Enter
Sleep 2s

Type "kirsch --new --budget-usd 1"
Sleep 400ms
Enter
Sleep 4s

Type "Add a --name flag so it greets someone by name. Keep the default greeting."
Sleep 600ms
Enter

# Kirsch reads the file and proposes a patch. Wait until the approval card is
# on screen: a key typed before it is lost, and a stray key releases the card.
Wait+Screen@120s /view diff/
Sleep 3s

# Approve this once. (Not Esc: on a pending card it cancels the turn.)
Type "y"

# Let the patch land and show it for a moment, then leave Kirsch off camera,
# whatever the model is doing next: Ctrl+C twice within a second force-quits
# in any state (Esc doesn't, if the status line is idle between tool rounds).
Wait+Screen@60s /patch applied/
Sleep 4s
Hide
Ctrl+C
Sleep 200ms
Ctrl+C
Sleep 2s
Type "clear"
Enter
Sleep 500ms
Show

Type "go run . --name Donovan"
Sleep 400ms
Enter
Sleep 4s

Type "git diff --stat"
Enter
Sleep 4s
