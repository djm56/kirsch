#!/bin/sh
# Fake hook: leaves a background child that keeps the hook's stdout and stderr
# open for 2 seconds, then exits at once with the status in $1 (0 when absent).
# The hook itself is done long before any test timeout, so a test with a short
# timeout sees that timeout end inside the runner's wait for the pipes, after the
# hook has already exited on its own.
( sleep 2 ) &
exit "${1:-0}"
