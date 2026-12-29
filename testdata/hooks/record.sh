#!/bin/sh
# Fake hook: writes its whole stdin to the file named by $1, then exits 0.
# It only finishes once stdin is closed, which is what a test of "stdin is
# written, then closed" relies on.
cat > "$1"
exit 0
