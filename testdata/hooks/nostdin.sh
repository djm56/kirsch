#!/bin/sh
# Fake hook: never reads its input and exits 0 at once. A hook is allowed to
# ignore its payload, so the runner must not fail or hang on the broken pipe.
exit 0
