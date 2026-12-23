# Kirsch demo: start, ask for a small change, approve the patch, run it.
#
# Render from the repository root (needs vhs and ttyd, and kirsch on PATH):
#   vhs doc/demo/demo.tape
# Writes doc/images/demo.gif (README, Terminal Trove) and doc/images/demo.mp4.
#
# The model key comes from your shell environment, the same variable your
# config names; it is never written in this file and never typed on screen.
# The demo runs in /tmp/kirsch-demo (doc/demo/setup.sh), so no home path shows.
# Model replies take a variable time: if a frame cuts off early, raise the
# Sleep after the request. Check every frame before publishing: no key, no
# home path, no leftover text from an earlier screen.

Output doc/images/demo.gif
Output doc/images/demo.mp4

Require kirsch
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
Type "bash doc/demo/setup.sh && cd /tmp/kirsch-demo && export PS1='$ ' && clear"
Enter
Sleep 1s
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

# Kirsch reads the file and proposes a patch; the approval card waits.
Sleep 25s

# Approve this once. (Not Esc: on a pending card it cancels the turn.)
Type "y"
Sleep 12s

Type "/quit"
Enter
Sleep 2s

Type "go run . --name Donovan"
Sleep 400ms
Enter
Sleep 4s

Type "git diff --stat"
Enter
Sleep 4s
