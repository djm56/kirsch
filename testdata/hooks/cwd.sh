#!/bin/sh
# Fake hook: writes its working directory (symlinks resolved) to the file named
# by $1.
pwd -P > "$1"
exit 0
