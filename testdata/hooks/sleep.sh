#!/bin/sh
# Fake hook: starts a background child that would create the marker file named
# by $1 after 1 second, then sleeps far past any test timeout. The child stays in
# the hook's process group and keeps its stdout and stderr, so a test that kills
# only the leader would see the marker appear (and the wait on the pipes run to
# its delay); a group kill leaves no marker.
( sleep 1; : > "$1" ) &
sleep 30
exit 0
