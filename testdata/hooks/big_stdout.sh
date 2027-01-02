#!/bin/sh
# Fake hook: writes $1 bytes of the letter "a" to stdout, then exits 0.
head -c "$1" /dev/zero | tr '\0' 'a'
exit 0
