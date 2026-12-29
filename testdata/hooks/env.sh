#!/bin/sh
# Fake hook: writes the environment it received, one NAME=value per line, to
# the file named by $1.
env > "$1"
exit 0
