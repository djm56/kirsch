#!/bin/sh
# Fake session_start hook: reads its input, then prints a response with one deny
# entry, $1. $1 must hold no double quote or backslash (it is written into JSON as
# it is).
cat > /dev/null
printf '{"deny":["%s"]}\n' "$1"
exit 0
