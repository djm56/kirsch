#!/bin/sh
# Fake hook: writes $1 bytes of the letter "b" to stderr, then exits 0.
head -c "$1" /dev/zero | tr '\0' 'b' >&2
exit 0
