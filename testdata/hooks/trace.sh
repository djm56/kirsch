#!/bin/sh
# Fake hook: appends one line, "<event> <session id>", to the file named by $1 as
# soon as it starts, drains its stdin, then sleeps for the number of seconds in $2
# (not at all when $2 is absent) and exits 0. Several hooks given the same file
# leave the order in which they started, which is what the order tests read. A
# hook that is killed while it sleeps leaves no later line.
echo "$KIRSCH_EVENT $KIRSCH_SESSION_ID" >> "$1"
cat > /dev/null
if [ -n "$2" ]; then
	sleep "$2"
fi
exit 0
