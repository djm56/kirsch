#!/usr/bin/env python3
"""A local fake Messages endpoint for the Milestone 6 Sprint 2 manual tests.

This is a test tool, not part of Kirsch. Nothing in the Kirsch build imports or
runs it. It answers POST /v1/messages with a scripted series of HTTP statuses so
the operator can watch Kirsch's retry behaviour without a real provider.

    python3 scripts/m6-fake-endpoint.py --port 8789 --sequence 529,529,200
        [--retry-after SECONDS] [--text "Hello from the fake endpoint."]
        [--tool-cut-off | --repeat-tool]

Each request takes the next status from --sequence; once the sequence is used up
the last entry repeats. A 200 returns a short streaming reply carrying --text.
Any other status returns a JSON error body, and --retry-after adds a
Retry-After header to a 429 or 529. Statuses run 200-599, except 204 and 304,
which cannot carry the error body. Kirsch refuses every redirect, so any 3xx in
the sequence shows up in Kirsch as a refused redirect, Location or not. Any
other method or path gets a 404.

The server binds 127.0.0.1 only. It logs a line for each request it answers, and
never prints the request path, headers or body, because the client sends its API
key in a header.

Config block to point Kirsch at it (the key variable only needs a non-empty
value, for example FAKE_ENDPOINT_KEY=x):

    [provider.fake]
    base_url = "http://127.0.0.1:8789/v1"
    auth = "x-api-key"
    api_key_env = "FAKE_ENDPOINT_KEY"
    model = "fake-model"
    [models]
    main = "fake"

With --tool-cut-off, the first 200 reply is not text: it is a read_file call
whose input stops in the middle of its JSON, ended by stop_reason max_tokens,
which is what a reply cut off at the output limit looks like. Every later 200
reply is the --text reply, so the next request, the one that carries Kirsch's
answer to the cut-off call, gets plain text. Kirsch shows the cut-off notice,
the failed tool card, then that text. Statuses other than 200 are unaffected.

With --repeat-tool, every 200 reply is a complete read_file call, ended by
stop_reason tool_use, and it is the same call each time: the same name and the
same input, with a new tool_use id on each reply. Kirsch runs the call, sends
the result, and gets the same call again, which is what a model stuck in a loop
does; the loop guard asks the user before it runs a call it has now been asked
for several times in a row with the same input. Statuses other than 200 are
unaffected. --repeat-tool and --tool-cut-off cannot be combined.

Stop it with Ctrl-C. Python 3 standard library only.
"""

import argparse
import json
import re
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HOST = "127.0.0.1"
PATH = "/v1/messages"

# Statuses inside the 200-599 range that this fake cannot answer validly: an
# HTTP client reads no body after a 204 or 304, but every reply here has one.
UNANSWERABLE = (204, 304)

DIGITS = re.compile(r"[0-9]+")

# The most request body, in bytes, that a 404 reply reads and discards before it
# answers. A larger body is left unread, so a client still sending it may see
# the connection reset instead of the 404.
DRAIN_LIMIT = 8 << 20


def sse(event, data):
    """Return one server-sent event block for a JSON-serialisable payload."""
    return "event: %s\ndata: %s\n\n" % (event, json.dumps(data))


def success_body(text):
    """Return the streaming reply for a 200: one text block, then end_turn."""
    return "".join([
        sse("message_start", {"type": "message_start",
                              "message": {"usage": {"input_tokens": 5, "output_tokens": 0}}}),
        sse("content_block_start", {"type": "content_block_start", "index": 0,
                                    "content_block": {"type": "text", "text": ""}}),
        sse("content_block_delta", {"type": "content_block_delta", "index": 0,
                                    "delta": {"type": "text_delta", "text": text}}),
        sse("content_block_stop", {"type": "content_block_stop", "index": 0}),
        sse("message_delta", {"type": "message_delta",
                              "delta": {"stop_reason": "end_turn"},
                              "usage": {"output_tokens": 9}}),
        sse("message_stop", {"type": "message_stop"}),
    ]).encode("utf-8")


def cut_off_body():
    """Return the streaming reply for a cut-off tool call.

    A read_file tool_use block whose streamed input ends mid-JSON, then
    stop_reason max_tokens. The input is not valid JSON on purpose.
    """
    return "".join([
        sse("message_start", {"type": "message_start",
                              "message": {"usage": {"input_tokens": 5, "output_tokens": 0}}}),
        sse("content_block_start", {"type": "content_block_start", "index": 0,
                                    "content_block": {"type": "tool_use", "id": "toolu_cutoff_1",
                                                      "name": "read_file", "input": {}}}),
        sse("content_block_delta", {"type": "content_block_delta", "index": 0,
                                    "delta": {"type": "input_json_delta",
                                              "partial_json": "{\"path\": \"README.m"}}),
        sse("content_block_stop", {"type": "content_block_stop", "index": 0}),
        sse("message_delta", {"type": "message_delta",
                              "delta": {"stop_reason": "max_tokens"},
                              "usage": {"output_tokens": 9}}),
        sse("message_stop", {"type": "message_stop"}),
    ]).encode("utf-8")


# The input every --repeat-tool reply carries, as the JSON text streamed in one
# input_json_delta. It is a constant so every reply has the same input.
REPEAT_INPUT = '{"path": "README.md"}'


def repeat_tool_body(n):
    """Return the streaming reply for --repeat-tool's n-th 200.

    A complete read_file tool_use block, then stop_reason tool_use. The name and
    the input are the same on every reply; only the id, which carries n, differs.
    """
    return "".join([
        sse("message_start", {"type": "message_start",
                              "message": {"usage": {"input_tokens": 5, "output_tokens": 0}}}),
        sse("content_block_start", {"type": "content_block_start", "index": 0,
                                    "content_block": {"type": "tool_use", "id": "toolu_repeat_%d" % n,
                                                      "name": "read_file", "input": {}}}),
        sse("content_block_delta", {"type": "content_block_delta", "index": 0,
                                    "delta": {"type": "input_json_delta",
                                              "partial_json": REPEAT_INPUT}}),
        sse("content_block_stop", {"type": "content_block_stop", "index": 0}),
        sse("message_delta", {"type": "message_delta",
                              "delta": {"stop_reason": "tool_use"},
                              "usage": {"output_tokens": 9}}),
        sse("message_stop", {"type": "message_stop"}),
    ]).encode("utf-8")


def error_body(status):
    """Return the Anthropic-shaped JSON error body for a non-200 status."""
    return json.dumps({"type": "error",
                       "error": {"type": "fake_error", "message": "fake %d" % status}}).encode("utf-8")


class State:
    """The request counter and the status sequence, shared across handler threads."""

    def __init__(self, sequence):
        """Start the counters at zero over a non-empty list of statuses."""
        self.sequence = sequence
        self.count = 0
        self.ok_count = 0
        self.lock = threading.Lock()

    def next(self):
        """Return (request number, status, 200 reply number) for the next request.

        Past the end of the sequence the last status repeats. The 200 reply
        number counts the 200 replies given so far, this one included, and is 0
        for any other status.
        """
        with self.lock:
            self.count += 1
            idx = min(self.count - 1, len(self.sequence) - 1)
            status = self.sequence[idx]
            if status == 200:
                self.ok_count += 1
                return self.count, status, self.ok_count
            return self.count, status, 0


def make_handler(state, retry_after, text, tool_cut_off, repeat_tool):
    """Build the request handler class bound to the given state and options."""

    class Handler(BaseHTTPRequestHandler):
        """One request: POST /v1/messages takes the next scripted status; anything else is 404."""

        def log_message(self, fmt, *args):
            """Silence the base class's own logging.

            The base class sends its per-request access line, which carries the
            request line with any query string, and its log_error lines through
            here to stderr.
            """

        def __getattr__(self, name):
            """Answer every method other than POST with 404 instead of the base class's 501.

            The base class dispatches a request to the method named "do_" plus
            the request method, and sends 501 when there is none; this supplies
            reply_not_found for every such name.
            """
            if name.startswith("do_"):
                return self.reply_not_found
            raise AttributeError(name)

        def do_POST(self):
            """Answer POST /v1/messages with the next status in the sequence; 404 for any other path."""
            if self.path != PATH:
                self.reply_not_found()
                return
            self.drain_body(None)

            n, status, ok_n = state.next()
            sent_retry_after = False
            if status == 200:
                if repeat_tool:
                    body = repeat_tool_body(ok_n)
                elif tool_cut_off and ok_n == 1:
                    body = cut_off_body()
                else:
                    body = success_body(text)
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
            else:
                body = error_body(status)
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                if retry_after is not None and status in (429, 529):
                    self.send_header("Retry-After", str(retry_after))
                    sent_retry_after = True
            self.send_header("Content-Length", str(len(body)))
            print("request %d: status %d, Retry-After %s"
                  % (n, status, "sent" if sent_retry_after else "not sent"), flush=True)
            self.finish_reply(body, "request %d" % n)

        def drain_body(self, limit):
            """Read and discard the request body so the client's write completes.

            Reads Content-Length bytes (none when the header is missing or not a
            number), at most limit of them when limit is not None. The content is
            never kept or printed.
            """
            try:
                length = int(self.headers.get("Content-Length") or 0)
            except ValueError:
                length = 0
            if limit is not None:
                length = min(length, limit)
            while length > 0:
                chunk = self.rfile.read(min(length, 65536))
                if not chunk:
                    break
                length -= len(chunk)

        def reply_not_found(self):
            """Answer 404, with a JSON body except to HEAD, and log the method but not the path.

            Reads and discards up to DRAIN_LIMIT bytes of request body first, so
            a client sending a large body is answered rather than reset.
            """
            self.drain_body(DRAIN_LIMIT)
            body = b'{"type":"error","error":{"type":"not_found_error","message":"fake 404"}}'
            self.send_response(404)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            print("not found: %r, status 404" % self.command, flush=True)
            self.finish_reply(b"" if self.command == "HEAD" else body, "not found")

        def finish_reply(self, body, label):
            """End the headers and write body; a client that has gone away is logged, not raised."""
            try:
                self.end_headers()
                if body:
                    self.wfile.write(body)
            except OSError as e:
                print("%s: reply not delivered (%s)" % (label, type(e).__name__), flush=True)

    return Handler


def parse_args(argv):
    """Parse and validate the command line. Exits 2 with a usage error on bad input."""
    p = argparse.ArgumentParser(description="Local fake Messages endpoint (test tool).")
    p.add_argument("--port", required=True, help="port to listen on, 1-65535")
    p.add_argument("--sequence", required=True,
                   help="comma-separated HTTP statuses, each 200-599 except 204 and 304; "
                        "the last repeats; Kirsch reports any 3xx as a refused redirect")
    p.add_argument("--retry-after", default=None,
                   help="whole seconds for a Retry-After header on 429 and 529 replies")
    p.add_argument("--text", default="Hello from the fake endpoint.",
                   help="text carried by a 200 reply")
    p.add_argument("--tool-cut-off", action="store_true",
                   help="make the first 200 reply a read_file call cut off mid-JSON by max_tokens; "
                        "later 200 replies carry --text")
    p.add_argument("--repeat-tool", action="store_true",
                   help="make every 200 reply the same complete read_file call, with a new "
                        "tool_use id each time; cannot be combined with --tool-cut-off")
    a = p.parse_args(argv)
    if a.tool_cut_off and a.repeat_tool:
        p.error("--tool-cut-off and --repeat-tool cannot be combined")

    def integer(label, raw, lo, hi):
        """Return raw as an int in lo-hi (hi None: no upper bound); usage error otherwise."""
        if not DIGITS.fullmatch(raw):
            p.error("%s must be digits 0-9 only, got %r" % (label, raw))
        v = int(raw)
        if v < lo or (hi is not None and v > hi):
            p.error("%s must be %d-%s, got %d" % (label, lo, hi if hi is not None else "up", v))
        return v

    port = integer("--port", a.port, 1, 65535)
    sequence = []
    for s in a.sequence.split(","):
        status = integer("--sequence entry", s.strip(), 200, 599)
        if status in UNANSWERABLE:
            p.error("--sequence entry %d cannot be answered (a 204 or 304 carries no body)" % status)
        sequence.append(status)
    retry_after = None
    if a.retry_after is not None:
        retry_after = integer("--retry-after", a.retry_after, 0, None)
    return port, sequence, retry_after, a.text, a.tool_cut_off, a.repeat_tool


def main(argv):
    """Serve on 127.0.0.1 until interrupted. Returns 1 if the port cannot be bound."""
    port, sequence, retry_after, text, tool_cut_off, repeat_tool = parse_args(argv)
    state = State(sequence)
    try:
        server = ThreadingHTTPServer((HOST, port), make_handler(state, retry_after, text, tool_cut_off, repeat_tool))
    except OSError as e:
        print("m6-fake-endpoint: cannot bind %s:%d: %s" % (HOST, port, e), file=sys.stderr)
        return 1
    print("base_url http://%s:%d/v1 sequence %s" % (HOST, port, ",".join(map(str, sequence))), flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
