#!/bin/sh
# Fake hook: prints one line on stderr and exits 3.
echo "hook refused" >&2
exit 3
