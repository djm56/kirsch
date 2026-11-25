#!/usr/bin/env bash
# Tests for scripts/m6-fake-endpoint.py.
#
#   bash scripts/m6-fake-endpoint-test.sh
#
# Starts the fake on a free local port, drives it with curl, and prints PASS or
# FAIL per case. The server is killed on exit. Exits non-zero if any case fails.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 1
FAKE=scripts/m6-fake-endpoint.py
WORK="$(mktemp -d)"
PID=""

passed=0
failed=0

stop_server() {
  if [ -n "$PID" ]; then
    kill "$PID" 2>/dev/null
    wait "$PID" 2>/dev/null
    PID=""
  fi
}
cleanup() {
  stop_server
  rm -rf "$WORK" 2>/dev/null || true
}
trap cleanup EXIT

# ok NAME CONDITION-EXIT-STATUS  — record one case.
ok() {
  if [ "$2" -eq 0 ]; then
    echo "PASS $1"
    passed=$((passed + 1))
  else
    echo "FAIL $1"
    failed=$((failed + 1))
  fi
}

# start ARGS... — run the fake in the background on a free port, retrying other
# ports when one is busy. Sets PORT and PID. Returns non-zero if none started.
start() {
  local _
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    # Truncate first: the redirect below runs in the background child, so a
    # previous run's output line could otherwise be mistaken for this start.
    : >"$WORK/out"
    PORT=$((20000 + RANDOM % 20000))
    python3 "$FAKE" --port "$PORT" "$@" >"$WORK/out" 2>"$WORK/err" &
    PID=$!
    local waited=0
    while [ "$waited" -lt 50 ]; do
      if [ -s "$WORK/out" ]; then
        return 0
      fi
      if ! kill -0 "$PID" 2>/dev/null; then
        break
      fi
      sleep 0.1
      waited=$((waited + 1))
    done
    wait "$PID" 2>/dev/null
    PID=""
  done
  return 1
}

URL() { echo "http://127.0.0.1:$PORT$1"; }

# req PATH CURL-ARGS... — send one request to PATH with the given curl arguments
# (method, headers, body); writes headers to $WORK/h, body to $WORK/b, and
# leaves the status code in STATUS. curl gives up after 10 seconds.
req() {
  local path=$1
  shift
  STATUS=$(curl -s --max-time 10 -o "$WORK/b" -D "$WORK/h" -w '%{http_code}' "$@" "$(URL "$path")")
}

# post PATH — POST an empty JSON object to PATH (see req).
post() { req "$1" -X POST -d '{}'; }

# bounded LIMIT ARGS... — run the fake with ARGS in the foreground of a
# watchdog: stdout to $WORK/bout, stderr to $WORK/berr. Leaves the exit status
# in RC, or 124 if the fake was still running after LIMIT seconds and was killed
# (a regression that lets bad arguments through would otherwise start serving
# and hang the suite).
bounded() {
  local limit=$1 waited=0 bpid
  shift
  python3 "$FAKE" "$@" >"$WORK/bout" 2>"$WORK/berr" &
  bpid=$!
  while kill -0 "$bpid" 2>/dev/null; do
    if [ "$waited" -ge $((limit * 10)) ]; then
      kill "$bpid" 2>/dev/null
      wait "$bpid" 2>/dev/null
      RC=124
      return
    fi
    sleep 0.1
    waited=$((waited + 1))
  done
  wait "$bpid"
  RC=$?
}

# Case: a 200 streams message_stop and the configured text, as event-stream.
stop_server
if start --sequence 200 --text "marker-text-123"; then
  post /v1/messages
  grep -q 'message_stop' "$WORK/b" && grep -q 'marker-text-123' "$WORK/b" \
    && grep -qi '^content-type: text/event-stream' "$WORK/h" && [ "$STATUS" = 200 ]
  ok "200 stream body" $?
else
  ok "200 stream body (server failed to start)" 1
fi

# Case: sequence 529,200 gives the error JSON first, then the stream. The 200 on
# the second request is the control that the first reply was a scripted 529.
stop_server
if start --sequence 529,200; then
  post /v1/messages
  first=$STATUS
  grep -q '"fake 529"' "$WORK/b" && grep -q '"type": "error"' "$WORK/b" && ! grep -qi '^retry-after' "$WORK/h"
  e=$?
  post /v1/messages
  [ "$first" = 529 ] && [ "$e" -eq 0 ] && [ "$STATUS" = 200 ] && grep -q 'message_stop' "$WORK/b"
  ok "sequence 529,200" $?
else
  ok "sequence 529,200 (server failed to start)" 1
fi

# Case: once the sequence is used up its last entry repeats. With 200,529 the
# first reply is the 200 (the control that the sequence was read in order), and
# requests 2, 3 and 4 must all be 529; a wrap-around would give 200 at request 3.
stop_server
if start --sequence 200,529; then
  got=""
  for _ in 1 2 3 4; do
    post /v1/messages
    got="$got$STATUS,"
  done
  [ "$got" = "200,529,529,529," ] && grep -q '^request 4: status 529' "$WORK/out"
  ok "last entry repeats (got $got)" $?
else
  ok "last entry repeats (server failed to start)" 1
fi

# Case: --retry-after 2 puts the header on a 429.
stop_server
if start --sequence 429 --retry-after 2; then
  post /v1/messages
  [ "$STATUS" = 429 ] && grep -qi '^retry-after: 2' "$WORK/h"
  ok "retry-after on 429" $?
else
  ok "retry-after on 429 (server failed to start)" 1
fi

# Case: --retry-after is not sent on a status other than 429 or 529 (500 here).
stop_server
if start --sequence 500 --retry-after 2; then
  post /v1/messages
  [ "$STATUS" = 500 ] && ! grep -qi '^retry-after' "$WORK/h"
  ok "no retry-after on 500" $?
else
  ok "no retry-after on 500 (server failed to start)" 1
fi

# Case: another path is 404, while the real path on the same server answers 200.
stop_server
if start --sequence 200; then
  post /v1/other
  other=$STATUS
  post /v1/messages
  [ "$other" = 404 ] && [ "$STATUS" = 200 ]
  ok "404 on other path" $?
else
  ok "404 on other path (server failed to start)" 1
fi

# Case: methods other than POST are 404 (not the base class's 501), HEAD with no
# body, and each is logged by method. POST /v1/messages on the same server
# answering 200 is the control.
stop_server
if start --sequence 200; then
  got=""
  for m in GET PUT DELETE OPTIONS PATCH BREW; do
    req /v1/messages -X "$m"
    got="$got$m=$STATUS,"
  done
  # HEAD over a raw HTTP/1.0 socket, so every byte the server sends after the
  # headers is counted (curl -I would not read a body that was wrongly sent).
  head_reply=$(python3 - "$PORT" <<'PY'
import socket, sys
s = socket.create_connection(("127.0.0.1", int(sys.argv[1])), timeout=10)
s.sendall(b"HEAD /v1/messages HTTP/1.0\r\n\r\n")
data = b""
while True:
    chunk = s.recv(4096)
    if not chunk:
        break
    data += chunk
head, _, body = data.partition(b"\r\n\r\n")
print(head.split(b" ")[1].decode(), len(body))
PY
)
  head_status=${head_reply% *}
  head_body=${head_reply#* }
  post /v1/messages
  [ "$got" = "GET=404,PUT=404,DELETE=404,OPTIONS=404,PATCH=404,BREW=404," ] \
    && [ "$head_status" = 404 ] && [ "$head_body" = 0 ] && [ "$STATUS" = 200 ] \
    && grep -q '^not found: BREW, status 404' "$WORK/out" \
    && grep -q '^not found: HEAD, status 404' "$WORK/out"
  ok "other methods 404 (got ${got}HEAD=$head_status)" $?
else
  ok "other methods 404 (server failed to start)" 1
fi

# Case: the API key header, the request body and the request path never reach
# the output. Each request carries its own marker: the key header and body on a
# POST to /v1/messages, and the key header plus a query string on a POST to a
# path that is answered 404. The absence check is paired with the log line each
# request must produce, so "no marker" means filtered, not "nothing written".
stop_server
if start --sequence 200; then
  key="CANARY-KEY-$RANDOM$RANDOM"
  bodymark="CANARY-BODY-$RANDOM$RANDOM"
  query="CANARY-QUERY-$RANDOM$RANDOM"
  req /v1/messages -X POST -H "x-api-key: $key" -d "{\"canary\":\"$bodymark\"}"
  s1=$STATUS
  req "/v1/other?k=$query" -X POST -H "x-api-key: $key" -d "{\"canary\":\"$bodymark\"}"
  s2=$STATUS
  stop_server
  leaked=""
  for mark in "$key" "$bodymark" "$query"; do
    if grep -qF "$mark" "$WORK/out" "$WORK/err"; then
      leaked="$leaked $mark"
    fi
  done
  [ "$s1" = 200 ] && [ "$s2" = 404 ] \
    && grep -q '^request 1: status 200' "$WORK/out" \
    && grep -q '^not found: POST, status 404' "$WORK/out" \
    && [ -z "$leaked" ]
  ok "no key, body or path in output (leaked:${leaked:- none})" $?
else
  ok "no key, body or path in output (server failed to start)" 1
fi

# Bad arguments: each must exit 2 with its own message on stderr, within 5
# seconds. The good-argument cases above are the control. Each runs on a free-
# looking port so a regression that serves cannot collide with a real fake.
stop_server
p=$((20000 + RANDOM % 20000))

# bad_arg NAME STDERR-TEXT ARGS... — one bounded bad-argument case.
bad_arg() {
  local name=$1 want=$2
  shift 2
  bounded 5 "$@"
  [ "$RC" -eq 2 ] && grep -qF -- "$want" "$WORK/berr"
  ok "$name (exit $RC)" $?
}

bad_arg "bad --sequence exits 2" "--sequence entry must be digits 0-9 only, got 'abc'" \
  --port "$p" --sequence abc
bad_arg "--sequence 1xx exits 2" "--sequence entry must be 200-599, got 100" \
  --port "$p" --sequence 100
bad_arg "--sequence 204 exits 2" "--sequence entry 204 cannot be answered" \
  --port "$p" --sequence 200,204
bad_arg "--sequence 304 exits 2" "--sequence entry 304 cannot be answered" \
  --port "$p" --sequence 304
bad_arg "bad --port 70000 exits 2" "--port must be 1-65535, got 70000" \
  --port 70000 --sequence 200
bad_arg "bad --port 0 exits 2" "--port must be 1-65535, got 0" \
  --port 0 --sequence 200
bad_arg "bad --retry-after -1 exits 2" "--retry-after must be digits 0-9 only, got '-1'" \
  --port "$p" --sequence 200 --retry-after -1
bad_arg "bad --retry-after +5 exits 2" "--retry-after must be digits 0-9 only, got '+5'" \
  --port "$p" --sequence 200 --retry-after +5

echo "passed=$passed failed=$failed"
[ "$failed" -eq 0 ] && [ "$passed" -gt 0 ]
