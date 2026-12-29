#!/bin/sh
# Fake session_start hook: reads its input, then prints text that is not JSON.
cat > /dev/null
printf 'this is not json\n'
exit 0
