#!/usr/bin/env bash
# Tests for scripts/m6-fake-endpoint.py.
#
#   bash scripts/m6-fake-endpoint-test.sh
#   M6_FAKE_BIN=path/to/copy.py bash scripts/m6-fake-endpoint-test.sh
#
# M6_FAKE_BIN names the fake under test, default scripts/m6-fake-endpoint.py;
# pointing it at a deliberately broken copy shows which case catches which fault.
# Starts the fake on a free local port, drives it with curl, and prints PASS or
# FAIL per case. The server is killed on exit. Exits non-zero if any case fails.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 1
FAKE="${M6_FAKE_BIN:-scripts/m6-fake-endpoint.py}"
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
# ports when one exits without printing its first line (a busy port). Sets PORT
# and PID, and LAST_PID to the process it launched last. Waits START_TICKS tenths
# of a second (default 50) for that line; a process still running after that is
# killed and reaped, and start returns non-zero without trying another port.
# Returns non-zero too if no port worked.
START_TICKS=50
start() {
  local _
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    # Truncate first: the redirect below runs in the background child, so a
    # previous run's output line could otherwise be mistaken for this start.
    : >"$WORK/out"
    PORT=$((20000 + RANDOM % 20000))
    python3 "$FAKE" --port "$PORT" "$@" >"$WORK/out" 2>"$WORK/err" &
    PID=$!
    LAST_PID=$PID
    local waited=0
    while [ "$waited" -lt "$START_TICKS" ]; do
      if [ -s "$WORK/out" ]; then
        return 0
      fi
      if ! kill -0 "$PID" 2>/dev/null; then
        break
      fi
      sleep 0.1
      waited=$((waited + 1))
    done
    # The line may have arrived during the last sleep, after the loop's check.
    if [ -s "$WORK/out" ]; then
      return 0
    fi
    # Still running after START_TICKS tenths: give up on it and kill it. A process
    # that exited without printing falls through to the next port instead.
    if [ "$waited" -ge "$START_TICKS" ] && kill -0 "$PID" 2>/dev/null; then
      kill "$PID" 2>/dev/null
      wait "$PID" 2>/dev/null
      PID=""
      return 1
    fi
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

# bounded LIMIT ARGS... — run the fake with ARGS in the background and poll it
# for up to LIMIT seconds: stdout to $WORK/bout, stderr to $WORK/berr. Leaves the exit status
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

# big_post PATH — POST a 4 MiB body to PATH over a raw HTTP/1.0 socket and print
# the status of the reply, or "reset <error name>" when the connection broke
# first. curl is no use here: it stops sending when the reply arrives early and
# reports the status even from a server that never read the body. The client's
# send and receive buffers are set to 4096 bytes (the OS may round that up)
# before connecting, so the client itself holds almost none of the body; whatever
# else absorbs it is the server's receive buffer, which is the platform's.
big_post() {
  python3 -I - "$PORT" "$1" <<'PY'
import socket, sys
port, path, n = int(sys.argv[1]), sys.argv[2], 4 << 20
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, 4096)
s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 4096)
s.settimeout(10)
try:
    s.connect(("127.0.0.1", port))
    s.sendall(("POST %s HTTP/1.0\r\nContent-Length: %d\r\n\r\n" % (path, n)).encode())
    sent = 0
    while sent < n:
        s.sendall(b"\0" * 65536)
        sent += 65536
    data = b""
    while True:
        chunk = s.recv(65536)
        if not chunk:
            break
        data += chunk
    print(data.split(b" ")[1].decode() if data else "empty")
except OSError as e:
    print("reset", type(e).__name__)
PY
}

# Case: a large POST to a wrong path is answered 404, not reset. The body is
# 4 MiB, under the fake's 8 MiB drain limit, and a server that answers without
# reading it is expected to reset the connection once the server's receive buffer
# is full; the client's own buffers are small (see big_post). The real path on
# the same server takes the same body and answers 200, the control that the large
# body itself is fine.
stop_server
if start --sequence 200; then
  big404=$(big_post /v1/other)
  big200=$(big_post /v1/messages)
  [ "$big404" = 404 ] && [ "$big200" = 200 ]
  ok "large POST to a wrong path gets 404 (got $big404; real path $big200)" $?
else
  ok "large POST to a wrong path gets 404 (server failed to start)" 1
fi

# Case: start gives up on a server that never prints its first line, killing
# and reaping it instead of waiting on it. A stand-in that only sleeps 8 seconds
# plays the server, and START_TICKS is cut to 5, so start must return in about
# half a second; the elapsed-time check fails a start that waits for the sleep to
# end instead of killing it. The control for the "gone" check is a live sleep
# process: kill -0 sees it before it is stopped, so the check can tell a live
# process from a reaped one.
stop_server
real_fake=$FAKE
printf 'import time\ntime.sleep(8)\n' >"$WORK/silent.py"
sleep 30 &
control_pid=$!
kill -0 "$control_pid" 2>/dev/null
control=$?
kill "$control_pid" 2>/dev/null
wait "$control_pid" 2>/dev/null
FAKE="$WORK/silent.py"
START_TICKS=5
start_t0=$SECONDS
start --sequence 200
start_rc=$?
start_elapsed=$((SECONDS - start_t0))
FAKE=$real_fake
START_TICKS=50
silent_pid=$LAST_PID
kill -0 "$silent_pid" 2>/dev/null
alive=$?
[ "$control" -eq 0 ] && [ "$start_rc" -ne 0 ] && [ "$alive" -ne 0 ] && [ -z "$PID" ] && [ "$start_elapsed" -lt 3 ]
ok "start fails and reaps a server that never prints (start rc $start_rc, alive rc $alive, ${start_elapsed}s)" $?
if [ "$alive" -eq 0 ]; then
  kill "$silent_pid" 2>/dev/null
fi

# Case: methods other than POST are 404 (not the base class's 501), HEAD with no
# body, and BREW and HEAD are checked to be logged by method. POST /v1/messages on the same server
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
    && grep -q "^not found: 'BREW', status 404" "$WORK/out" \
    && grep -q "^not found: 'HEAD', status 404" "$WORK/out"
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
    && grep -q "^not found: 'POST', status 404" "$WORK/out" \
    && [ -z "$leaked" ]
  ok "no key, body or path in output (leaked:${leaked:- none})" $?
else
  ok "no key, body or path in output (server failed to start)" 1
fi

# cut_input — read the reply in $WORK/b and print the tool input it streams, or
# "none" when it streams none: the partial_json fragments joined, then "valid"
# or "invalid" by whether they parse as JSON.
cut_input() {
  python3 -I - "$WORK/b" <<'PY'
import json, sys
frags = []
for line in open(sys.argv[1], encoding="utf-8"):
    if line.startswith("data: "):
        d = json.loads(line[6:]).get("delta", {})
        if d.get("type") == "input_json_delta":
            frags.append(d["partial_json"])
if not frags:
    print("none")
else:
    text = "".join(frags)
    try:
        json.loads(text)
        print("valid", text)
    except ValueError:
        print("invalid", text)
PY
}

# Case: --tool-cut-off makes the first 200 a read_file call with unparseable
# input and stop_reason max_tokens, and every later 200 the --text reply with
# end_turn. The reply body is checked per request: the cut-off one carries
# neither the text nor end_turn, the later ones neither max_tokens nor a tool
# call. The same server without the flag is the control that a first 200 is
# otherwise the text reply.
stop_server
if start --sequence 200 --text "marker-after-cut" --tool-cut-off; then
  post /v1/messages
  first_stop=$STATUS
  first_input=$(cut_input)
  grep -q '"stop_reason": "max_tokens"' "$WORK/b" && grep -q '"name": "read_file"' "$WORK/b" \
    && ! grep -q 'marker-after-cut' "$WORK/b" && ! grep -q 'end_turn' "$WORK/b"
  first_ok=$?
  post /v1/messages
  grep -q '"stop_reason": "end_turn"' "$WORK/b" && grep -q 'marker-after-cut' "$WORK/b" \
    && ! grep -q 'max_tokens' "$WORK/b" && ! grep -q 'tool_use' "$WORK/b"
  second_ok=$?
  post /v1/messages
  grep -q 'marker-after-cut' "$WORK/b" && ! grep -q 'max_tokens' "$WORK/b"
  third_ok=$?
  [ "$first_stop" = 200 ] && [ "${first_input%% *}" = invalid ] && [ "$first_ok" -eq 0 ] \
    && [ "$second_ok" -eq 0 ] && [ "$third_ok" -eq 0 ]
  ok "tool-cut-off: cut-off call first, text after (input: $first_input)" $?
else
  ok "tool-cut-off: cut-off call first, text after (server failed to start)" 1
fi

stop_server
if start --sequence 200 --text "marker-plain"; then
  post /v1/messages
  grep -q 'marker-plain' "$WORK/b" && grep -q '"stop_reason": "end_turn"' "$WORK/b" \
    && ! grep -q 'max_tokens' "$WORK/b" && [ "$(cut_input)" = none ]
  ok "no tool-cut-off: first 200 is the text reply" $?
else
  ok "no tool-cut-off: first 200 is the text reply (server failed to start)" 1
fi

# Case: with --tool-cut-off the cut-off reply goes to the first 200, not the
# first request. In 529,200 the 529 stays an error and the 200 after it is the
# cut-off call.
stop_server
if start --sequence 529,200 --tool-cut-off; then
  post /v1/messages
  first=$STATUS
  post /v1/messages
  [ "$first" = 529 ] && [ "$STATUS" = 200 ] && grep -q '"stop_reason": "max_tokens"' "$WORK/b"
  ok "tool-cut-off after a 529: the first 200 is the cut-off call" $?
else
  ok "tool-cut-off after a 529 (server failed to start)" 1
fi

# repeat_calls — read the reply in $WORK/b and print "<tool_use id> <tool name>
# <joined input_json_delta text> <stop_reason>", or "none" when it has no
# tool_use block.
repeat_calls() {
  python3 -I - "$WORK/b" <<'PY'
import json, sys
tid = name = stop = None
frags = []
for line in open(sys.argv[1], encoding="utf-8"):
    if not line.startswith("data: "):
        continue
    d = json.loads(line[6:])
    cb = d.get("content_block", {})
    if cb.get("type") == "tool_use":
        tid, name = cb["id"], cb["name"]
    delta = d.get("delta", {})
    if delta.get("type") == "input_json_delta":
        frags.append(delta["partial_json"])
    if "stop_reason" in delta:
        stop = delta["stop_reason"]
print("none" if tid is None else "%s %s %s %s" % (tid, name, "".join(frags).replace(" ", "_"), stop))
PY
}

# Case: --repeat-tool makes every 200 the same complete read_file call, with the
# same name and input each time and a new id each time, ended by tool_use. Three
# replies are compared, so a reply that varies on the second or third is caught.
# The same server without the flag is the control that a 200 is otherwise text,
# and a 529 ahead of the 200s stays an error.
stop_server
if start --sequence 529,200 --repeat-tool; then
  post /v1/messages
  first=$STATUS
  post /v1/messages
  r1=$(repeat_calls)
  post /v1/messages
  r2=$(repeat_calls)
  post /v1/messages
  r3=$(repeat_calls)
  # Fields: id, name, input, stop_reason. Compare everything but the id.
  tail1=${r1#* }
  tail2=${r2#* }
  tail3=${r3#* }
  id1=${r1%% *}
  id2=${r2%% *}
  id3=${r3%% *}
  [ "$first" = 529 ] && [ "$tail1" = "read_file {\"path\":_\"README.md\"} tool_use" ] \
    && [ "$tail1" = "$tail2" ] && [ "$tail2" = "$tail3" ] \
    && [ "$id1" != "$id2" ] && [ "$id2" != "$id3" ] && [ "$id1" != "$id3" ]
  ok "repeat-tool: same call each time, new id each time ($r1 | $r2 | $r3)" $?
else
  ok "repeat-tool: same call each time, new id each time (server failed to start)" 1
fi

# Case: --repeat-tool and --tool-cut-off together are a usage error.
stop_server
p=$((20000 + RANDOM % 20000))
bounded 5 --port "$p" --sequence 200 --repeat-tool --tool-cut-off
[ "$RC" -eq 2 ] && grep -qF -- "--tool-cut-off and --repeat-tool cannot be combined" "$WORK/berr"
ok "repeat-tool with tool-cut-off exits 2 (exit $RC)" $?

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
