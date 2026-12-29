#!/bin/sh
# Fake session_start hook: prints one object, then more than the 64 KiB stdout cap
# of spaces, then a second object. The runner keeps only the first 64 KiB, which is
# the first object and spaces: a valid single object. The whole output is two
# values, which the design calls a failure, so the host must fail the hook because
# the capture was cut, not because of what the kept part parses as.
cat > /dev/null
printf '{"context":"a"}'
head -c 70000 /dev/zero | tr '\0' ' '
printf '{"context":"b"}'
exit 0
