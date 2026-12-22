package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Shared helpers for the -api openai-chat mode. Every test talks to an
// httptest server on loopback; none touches a real endpoint.
// ---------------------------------------------------------------------------

const chatToolArgs = `{"path":"README.md"}`

// chatOpts returns options for a live chat run against baseURL with no key and
// no pause between requests.
func chatOpts(baseURL, outDir string, models ...string) options {
	return options{
		run:     true,
		api:     apiChat,
		name:    "lmstudio",
		baseURL: baseURL,
		models:  models,
		outDir:  outDir,
		pause:   0,
		getenv:  os.Getenv,
	}
}

// chatSSE joins chunks into an SSE body, one `data:` event each, ended by [DONE].
func chatSSE(chunks ...string) string {
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString("data: " + c + "\n\n")
	}
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

// chatDelta returns a chunk whose delta carries one string field.
func chatDelta(field, text string) string {
	return fmt.Sprintf(`{"choices":[{"index":0,"delta":{%q:%q},"finish_reason":null}]}`, field, text)
}

// chatFinish returns a chunk that ends the choice with a finish_reason.
func chatFinish(reason string) string {
	return fmt.Sprintf(`{"choices":[{"index":0,"delta":{},"finish_reason":%q}]}`, reason)
}

// chatToolDelta returns a tool_calls delta for the call at index.
func chatToolDelta(index int, id, name, args string) string {
	return fmt.Sprintf(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":%d,"id":%q,"type":"function","function":{"name":%q,"arguments":%s}}]},"finish_reason":null}]}`,
		index, id, name, mustJSONString(args))
}

// mustJSONString returns s as a JSON string literal.
func mustJSONString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

const chatUsageChunk = `{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`

// chatTextStream is a plain answer with usage in the final chunk.
var chatTextStream = chatSSE(chatDelta("content", "po"), chatDelta("content", "ng"), chatFinish("stop"), chatUsageChunk)

// chatToolStream carries one tool call whose arguments are split across three chunks.
var chatToolStream = chatSSE(
	chatToolDelta(0, "call_1", "read_file", ""),
	chatToolDelta(0, "", "", `{"pa`),
	chatToolDelta(0, "", "", `th":"READ`),
	chatToolDelta(0, "", "", `ME.md"}`),
	chatFinish("tool_calls"),
	chatUsageChunk,
)

// chatReasoningStreams are C3 streams, one per reasoning form.
var chatReasoningStreams = map[string]string{
	"reasoning_content": chatSSE(chatDelta("reasoning_content", "17 times 20 is 340. "), chatDelta("reasoning_content", "Plus 51."), chatDelta("content", "391"), chatFinish("stop"), chatUsageChunk),
	"reasoning":         chatSSE(chatDelta("reasoning", "Work it out."), chatDelta("content", "391"), chatFinish("stop"), chatUsageChunk),
	// The opening tag is split across two chunks on purpose.
	"think-tags": chatSSE(chatDelta("content", "<thi"), chatDelta("content", "nk>Work it out.</think>"), chatDelta("content", "391"), chatFinish("stop"), chatUsageChunk),
	// Only the closing tag: the opening one was in the prompt template.
	"think-close-tag": chatSSE(chatDelta("content", "Work it out.</think>"), chatDelta("content", "391"), chatFinish("stop"), chatUsageChunk),
	"none":            chatSSE(chatDelta("content", "391"), chatFinish("stop"), chatUsageChunk),
}

// chatSeen is one request a fake server received.
type chatSeen struct {
	Method, Path, Scenario string
	Header                 http.Header
	Body                   []byte
}

// chatFake is a fake Chat Completions server. It recognises each probe scenario
// from the request and answers it with a fixture unless respond takes over.
type chatFake struct {
	*httptest.Server
	mu   sync.Mutex
	seen []chatSeen
}

// scenarioOfChatRequest names the probe scenario a request belongs to.
func scenarioOfChatRequest(r *http.Request, body []byte) string {
	if r.Method == http.MethodGet {
		return scenarioC0
	}
	var req struct {
		Model    string            `json:"model"`
		Tools    []json.RawMessage `json:"tools"`
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	switch {
	case req.Model == chatNoSuchModel:
		return scenarioC4
	case len(req.Tools) > 0:
		return scenarioC2
	case len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "17"):
		return scenarioC3
	}
	return scenarioC1
}

// newChatFake starts a fake server. respond, if not nil, is offered every
// request first and returns true when it has answered it. c3 is the C3 stream
// to serve; empty means the reasoning_content one.
func newChatFake(t *testing.T, c3 string, respond func(scenario string, w http.ResponseWriter, r *http.Request) bool) *chatFake {
	t.Helper()
	if c3 == "" {
		c3 = chatReasoningStreams["reasoning_content"]
	}
	f := &chatFake{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		scenario := scenarioOfChatRequest(r, body)
		f.mu.Lock()
		f.seen = append(f.seen, chatSeen{r.Method, r.URL.Path, scenario, r.Header.Clone(), body})
		f.mu.Unlock()
		if respond != nil && respond(scenario, w, r) {
			return
		}
		stream := func(s string) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, s)
		}
		switch scenario {
		case scenarioC0:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"some-model","object":"model"}]}`)
		case scenarioC1:
			stream(chatTextStream)
		case scenarioC2:
			stream(chatToolStream)
		case scenarioC3:
			stream(c3)
		case scenarioC4:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"model not found","type":"invalid_request_error","code":"model_not_found"}}`)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// requests returns a copy of the requests seen so far.
func (f *chatFake) requests() []chatSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]chatSeen(nil), f.seen...)
}

// runChatOnce runs the probe in chat mode and returns the output directory, the
// printed output and the error.
func runChatOnce(t *testing.T, baseURL string, mutate func(*options), models ...string) (dir, out string, err error) {
	t.Helper()
	dir = t.TempDir()
	opts := chatOpts(baseURL, dir, models...)
	if mutate != nil {
		mutate(&opts)
	}
	var buf bytes.Buffer
	err = run(context.Background(), opts, &buf)
	return dir, buf.String(), err
}

// ---------------------------------------------------------------------------
// Dry run, flags and refusals before any request.
// ---------------------------------------------------------------------------

// TestChatDryRun checks the plan and request count for chat mode, and that a
// dry run makes no request.
func TestChatDryRun(t *testing.T) {
	fake := newChatFake(t, "", nil)
	opts := chatOpts(fake.URL, "", "model-a", "model-b")
	opts.run = false
	var out bytes.Buffer
	if err := run(context.Background(), opts, &out); err != nil {
		t.Fatalf("dry run failed: %v", err)
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("dry run made %d requests, want 0", n)
	}
	text := out.String()
	// C0 once, then C1 to C4 for each of two models.
	for _, want := range []string{"Planned 9 requests (api: openai-chat, name: lmstudio, auth: none):", "Total: 9 requests"} {
		if !strings.Contains(text, want) {
			t.Errorf("dry run output missing %q, got:\n%s", want, text)
		}
	}
	planLine := regexp.MustCompile(`^\s+\d+\.\s+(\S+)\s+(C\d\S*)\s+(GET|POST)\s+(/models|/chat/completions)$`)
	var lines int
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, " ") {
			continue
		}
		lines++
		m := planLine.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("plan line is malformed: %q", line)
			continue
		}
		seen[m[2]] = true
	}
	if lines != 9 {
		t.Errorf("plan has %d lines, want 9", lines)
	}
	for _, sc := range append([]string{scenarioC0}, chatScenarioNames...) {
		if !seen[sc] {
			t.Errorf("plan lacks scenario %s", sc)
		}
	}
}

// TestChatDryRunAuthLabel checks the plan header shows "none" whenever no key
// will be sent (no key, or a key with no -send-key on loopback) and the header
// mode when one will be, defaulting to bearer.
func TestChatDryRunAuthLabel(t *testing.T) {
	cases := []struct {
		key, auth string
		sendKey   bool
		want      string
	}{
		{"", "", false, "auth: none"},
		{"SENTINEL-label-31", "", false, "auth: none"},
		{"SENTINEL-label-31", authXAPIKey, false, "auth: none"},
		{"", "", true, "auth: none"}, // asked to send, but there is no key to send
		{"SENTINEL-label-31", "", true, "auth: bearer"},
		{"SENTINEL-label-31", authXAPIKey, true, "auth: x-api-key"},
	}
	for _, tc := range cases {
		opts := chatOpts("http://127.0.0.1:1234/v1", "", "m")
		opts.run, opts.key, opts.auth, opts.sendKey = false, tc.key, tc.auth, tc.sendKey
		var out bytes.Buffer
		if err := run(context.Background(), opts, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("key=%q auth=%q sendKey=%v: want %q in %q", tc.key, tc.auth, tc.sendKey, tc.want, out.String())
		}
		if strings.Contains(out.String(), "SENTINEL-label-31") {
			t.Errorf("the key was printed: %q", out.String())
		}
	}
}

// TestChatDryRunRefusesUnboundHost checks a dry run against a host that may not
// have the key is refused like a live run, with no request made.
func TestChatDryRunRefusesUnboundHost(t *testing.T) {
	opts := chatOpts("https://api.example.invalid/v1", "", "m")
	opts.run, opts.key = false, "SENTINEL-dry-bound-77"
	var out bytes.Buffer
	err := run(context.Background(), opts, &out)
	if err == nil || !strings.Contains(err.Error(), "api.example.invalid") || !strings.Contains(err.Error(), "-send-key") {
		t.Fatalf("expected a refusal naming the host and -send-key, got: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("a refused dry run printed a plan: %q", out.String())
	}
}

// TestChatUnknownAPIRefused checks an unknown -api value is refused, live or
// dry, before any request.
func TestChatUnknownAPIRefused(t *testing.T) {
	fake := newChatFake(t, "", nil)
	for _, live := range []bool{true, false} {
		opts := chatOpts(fake.URL, t.TempDir(), "m")
		opts.run = live
		opts.api = "openai-responses"
		err := run(context.Background(), opts, io.Discard)
		if err == nil {
			t.Fatalf("run=%v: expected an error", live)
		}
		for _, want := range []string{"openai-responses", apiMessages, apiChat} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("run=%v: error should name %q, got: %v", live, want, err)
			}
		}
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("made %d requests, want 0", n)
	}
	if api, err := resolveAPI(""); err != nil || api != apiMessages {
		t.Errorf("resolveAPI(\"\") = %q, %v; want %q", api, err, apiMessages)
	}
}

// TestChatRequiredFlags checks -base-url, -models and -name are required, with
// no request made, and that an invalid -name is refused like a model name.
func TestChatRequiredFlags(t *testing.T) {
	fake := newChatFake(t, "", nil)
	cases := []struct {
		name   string
		mutate func(*options)
		want   string
	}{
		{"no base url", func(o *options) { o.baseURL = "" }, "-base-url is required"},
		{"no models", func(o *options) { o.models = nil }, "-models is required"},
		{"no name", func(o *options) { o.name = "" }, "-name is required"},
		{"bad name", func(o *options) { o.name = "../escape" }, "invalid -name"},
		{"reserved name", func(o *options) { o.name = "_global" }, "invalid -name"},
		{"plain http non-loopback", func(o *options) { o.baseURL = "http://example.com/v1" }, "https"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runChatOnce(t, fake.URL, tc.mutate, "m")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got: %v", tc.want, err)
			}
		})
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("made %d requests, want 0", n)
	}
}

// TestChatParseFlags checks chat mode leaves -base-url, -models and -auth unset
// unless given, so runChat can require them, and that the Messages defaults
// are untouched.
func TestChatParseFlags(t *testing.T) {
	oldArgs, oldFlags := os.Args, flag.CommandLine
	defer func() { os.Args, flag.CommandLine = oldArgs, oldFlags }()
	parse := func(args ...string) options {
		os.Args = append([]string{"kirsch-probe"}, args...)
		flag.CommandLine = flag.NewFlagSet("kirsch-probe", flag.ContinueOnError)
		return parseFlags()
	}

	o := parse()
	if o.api != apiMessages || o.baseURL != defaultBaseURL || len(o.models) != 5 || o.auth != authXAPIKey {
		t.Errorf("Messages defaults changed: %+v", o)
	}
	o = parse("-api", "openai-chat")
	if o.baseURL != "" || o.models != nil || o.auth != "" || o.name != "" {
		t.Errorf("chat mode kept a Messages default: %+v", o)
	}
	o = parse("-api", "openai-chat", "-base-url", "http://127.0.0.1:1234/v1", "-models", "m1,m2", "-name", "lmstudio", "-auth", "x-api-key")
	if o.baseURL != "http://127.0.0.1:1234/v1" || len(o.models) != 2 || o.name != "lmstudio" || o.auth != authXAPIKey {
		t.Errorf("chat mode dropped an explicit flag: %+v", o)
	}
	if o.sendKey {
		t.Errorf("-send-key must default to off: %+v", o)
	}
	o = parse("-api", "openai-chat", "-send-key")
	if !o.sendKey {
		t.Errorf("-send-key was not read: %+v", o)
	}
}

// TestChatDefaultOutDir checks the default directory is
// testdata/probe/<name>/<YYYY-MM-DDTHHMMZ> in UTC.
func TestChatDefaultOutDir(t *testing.T) {
	loc := time.FixedZone("plus2", 2*3600)
	got := defaultChatOutDir("lmstudio", time.Date(2026, 12, 22, 17, 5, 59, 0, loc))
	want := filepath.Join("testdata", "probe", "lmstudio", "2026-12-22T1505Z")
	if got != want {
		t.Errorf("defaultChatOutDir = %q, want %q", got, want)
	}
}

// TestChatOutDirNonEmptyRefused checks a live chat run refuses a non-empty
// output directory before any request.
func TestChatOutDirNonEmptyRefused(t *testing.T) {
	fake := newChatFake(t, "", nil)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "earlier.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := run(context.Background(), chatOpts(fake.URL, dir, "m"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("expected a non-empty refusal, got: %v", err)
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("made %d requests, want 0", n)
	}
}

// ---------------------------------------------------------------------------
// Recording the scenarios.
// ---------------------------------------------------------------------------

// TestChatScenariosRecorded runs every scenario against the fake and checks
// the files, the requests and the summary.
func TestChatScenariosRecorded(t *testing.T) {
	fake := newChatFake(t, "", nil)
	dir, out, err := runChatOnce(t, fake.URL, nil, "model-a")
	if err != nil {
		t.Fatalf("run failed (C4's 404 must not stop it): %v", err)
	}
	if !strings.Contains(out, "# Chat Completions Probe Results (name: lmstudio, auth: none)") {
		t.Errorf("the summary was not printed, got:\n%s", out)
	}

	// Files: five per scenario (request.json only for POSTs), under _global/ for C0.
	for _, f := range []string{"C0-models.status", "C0-models.headers.json", "C0-models.sse", "C0-models.session"} {
		mustReadFile(t, filepath.Join(dir, "_global", f))
	}
	for _, sc := range chatScenarioNames {
		for _, ext := range []string{".request.json", ".sse", ".headers.json", ".status", ".session"} {
			mustReadFile(t, filepath.Join(dir, "model-a", sc+ext))
		}
	}
	mustReadFile(t, filepath.Join(dir, "SUMMARY.md"))

	// Requests: POST <base>/chat/completions, stream on, usage asked for.
	for _, r := range fake.requests() {
		if r.Scenario == scenarioC0 {
			if r.Method != "GET" || r.Path != "/models" {
				t.Errorf("C0 was %s %s", r.Method, r.Path)
			}
			continue
		}
		if r.Method != "POST" || r.Path != "/chat/completions" {
			t.Errorf("%s was %s %s", r.Scenario, r.Method, r.Path)
		}
		var req map[string]interface{}
		if err := json.Unmarshal(r.Body, &req); err != nil {
			t.Fatal(err)
		}
		if req["stream"] != true {
			t.Errorf("%s: stream = %v, want true", r.Scenario, req["stream"])
		}
		opts, _ := req["stream_options"].(map[string]interface{})
		if opts["include_usage"] != true {
			t.Errorf("%s: stream_options.include_usage = %v, want true", r.Scenario, opts["include_usage"])
		}
		switch r.Scenario {
		case scenarioC2:
			tools, _ := req["tools"].([]interface{})
			if len(tools) != 1 {
				t.Fatalf("C2 sent %d tools, want 1", len(tools))
			}
			tool, _ := tools[0].(map[string]interface{})
			fn, _ := tool["function"].(map[string]interface{})
			if tool["type"] != "function" || fn["name"] != "read_file" || fn["parameters"] == nil {
				t.Errorf("C2 tool is not in OpenAI format: %v", tool)
			}
		case scenarioC4:
			if req["model"] != chatNoSuchModel {
				t.Errorf("C4 model = %v, want %s", req["model"], chatNoSuchModel)
			}
		default:
			if req["model"] != "model-a" {
				t.Errorf("%s model = %v, want model-a", r.Scenario, req["model"])
			}
		}
	}

	// Summary.
	summary := readJSONMap(t, filepath.Join(dir, "summary.json"))
	for k, want := range map[string]string{"api": "openai-chat", "name": "lmstudio", "auth": "none"} {
		if summary[k] != want {
			t.Errorf("summary %s = %v, want %q", k, summary[k], want)
		}
	}
	u := strings.TrimPrefix(fake.URL, "http://")
	if summary["base_host"] != u {
		t.Errorf("summary base_host = %v, want %q", summary["base_host"], u)
	}

	c1 := scenarioSummary(t, dir, "model-a", scenarioC1)
	if c1["status"] != float64(200) || c1["finish_reason"] != "stop" || c1["text_len"] != float64(4) || c1["usage_at_end"] != true || c1["reasoning"] != "none" || c1["done"] != true {
		t.Errorf("C1 summary wrong: %v", c1)
	}
	c2 := scenarioSummary(t, dir, "model-a", scenarioC2)
	calls, _ := c2["tool_calls"].([]interface{})
	if c2["finish_reason"] != "tool_calls" || len(calls) != 1 || c2["usage_at_end"] != true {
		t.Fatalf("C2 summary wrong: %v", c2)
	}
	call, _ := calls[0].(map[string]interface{})
	if call["name"] != "read_file" || call["id"] != "call_1" || call["arguments_valid_json"] != true || call["arguments_len"] != float64(len(chatToolArgs)) {
		t.Errorf("C2 tool call wrong (arguments must be joined from the deltas): %v", call)
	}
	c3 := scenarioSummary(t, dir, "model-a", scenarioC3)
	if c3["reasoning"] != "reasoning_content" || c3["usage_at_end"] != true || c3["text_len"] != float64(3) {
		t.Errorf("C3 summary wrong: %v", c3)
	}
	c4 := scenarioSummary(t, dir, "model-a", scenarioC4)
	if c4["status"] != float64(404) || !strings.Contains(fmt.Sprint(c4["error"]), "model not found") {
		t.Errorf("C4 summary should record the 404 and its error object: %v", c4)
	}
	if got := strings.TrimSpace(string(mustReadFile(t, filepath.Join(dir, "model-a", scenarioC4+".status")))); got != "404" {
		t.Errorf("C4 .status = %q, want 404", got)
	}
}

// TestChatReasoningForms checks every reasoning form is recorded for C3, from
// the full run through to summary.json.
func TestChatReasoningForms(t *testing.T) {
	for form, stream := range chatReasoningStreams {
		t.Run(form, func(t *testing.T) {
			fake := newChatFake(t, stream, nil)
			dir, _, err := runChatOnce(t, fake.URL, nil, "m")
			if err != nil {
				t.Fatal(err)
			}
			c3 := scenarioSummary(t, dir, "m", scenarioC3)
			if c3["reasoning"] != form {
				t.Errorf("reasoning = %v, want %q", c3["reasoning"], form)
			}
			if form != "none" && form != "think-tags" && form != "think-close-tag" && c3["reasoning_len"].(float64) == 0 {
				t.Errorf("reasoning_len should count the reasoning text: %v", c3)
			}
		})
	}
}

// TestChatMultipleModels checks C1 to C4 run for each model, and that C4's 404
// does not stop the run before the second model.
func TestChatMultipleModels(t *testing.T) {
	fake := newChatFake(t, "", nil)
	dir, _, err := runChatOnce(t, fake.URL, nil, "model-a", "model-b")
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if n := len(fake.requests()); n != 9 {
		t.Errorf("made %d requests, want 9", n)
	}
	for _, m := range []string{"model-a", "model-b"} {
		if st := scenarioSummary(t, dir, m, scenarioC4)["status"]; st != float64(404) {
			t.Errorf("%s C4 status = %v, want 404", m, st)
		}
	}
}

// TestChatSessionAndIdentity checks every request carries the probe's
// User-Agent and its own session ID, and the ID is recorded.
func TestChatSessionAndIdentity(t *testing.T) {
	fake := newChatFake(t, "", nil)
	dir, _, err := runChatOnce(t, fake.URL, nil, "m")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, r := range fake.requests() {
		if got := r.Header.Get("User-Agent"); got != "kirsch-probe/0.1" {
			t.Errorf("%s User-Agent = %q", r.Scenario, got)
		}
		id := r.Header.Get("x-opencode-session")
		if id == "" || ids[id] {
			t.Errorf("%s session ID %q is empty or reused", r.Scenario, id)
		}
		ids[id] = true
		if r.Header.Get("anthropic-version") != "" {
			t.Errorf("%s sent anthropic-version in chat mode", r.Scenario)
		}
	}
	got := strings.TrimSpace(string(mustReadFile(t, filepath.Join(dir, "m", scenarioC1+".session"))))
	if got == "" || !ids[got] {
		t.Errorf("C1 .session = %q, not one of the IDs sent", got)
	}
}

// ---------------------------------------------------------------------------
// Auth.
// ---------------------------------------------------------------------------

// TestChatKeylessLoopbackSendsNoAuth checks a keyless run on loopback sends no
// auth header of either kind, and records auth "none".
func TestChatKeylessLoopbackSendsNoAuth(t *testing.T) {
	fake := newChatFake(t, "", nil)
	// -auth is named so the test shows it makes no difference without a key.
	dir, _, err := runChatOnce(t, fake.URL, func(o *options) { o.auth = authXAPIKey }, "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.requests()) == 0 {
		t.Fatal("no requests were made")
	}
	for _, r := range fake.requests() {
		for _, h := range []string{"Authorization", "x-api-key"} {
			if _, ok := r.Header[http.CanonicalHeaderKey(h)]; ok {
				t.Errorf("%s sent %s with no key", r.Scenario, h)
			}
		}
	}
	if got := readJSONMap(t, filepath.Join(dir, "summary.json"))["auth"]; got != "none" {
		t.Errorf("summary auth = %v, want none", got)
	}
}

// TestChatLoopbackKeyNotSentByDefault checks a key in the environment is not
// sent to a loopback server unless -send-key is given: no auth header of either
// kind reaches it, on any request, and the record says auth "none". The
// -auth mode makes no difference.
func TestChatLoopbackKeyNotSentByDefault(t *testing.T) {
	const key = "SENTINEL-loopback-held-6c20"
	for _, mode := range []string{"", authBearer, authXAPIKey} {
		t.Run("auth="+mode, func(t *testing.T) {
			fake := newChatFake(t, "", nil)
			dir, out, err := runChatOnce(t, fake.URL, func(o *options) { o.key, o.auth = key, mode }, "m")
			if err != nil {
				t.Fatal(err)
			}
			if len(fake.requests()) == 0 {
				t.Fatal("no requests were made")
			}
			for _, r := range fake.requests() {
				for _, h := range []string{"Authorization", "x-api-key"} {
					if _, ok := r.Header[http.CanonicalHeaderKey(h)]; ok {
						t.Errorf("%s sent %s though -send-key was not given", r.Scenario, h)
					}
				}
				if strings.Contains(fmt.Sprint(r.Header), key) {
					t.Errorf("%s carried the key in some header: %v", r.Scenario, r.Header)
				}
			}
			if got := readJSONMap(t, filepath.Join(dir, "summary.json"))["auth"]; got != "none" {
				t.Errorf("summary auth = %v, want none", got)
			}
			if !strings.Contains(out, "auth: none") {
				t.Errorf("the printed summary should say auth: none, got:\n%s", out)
			}
		})
	}
}

// TestChatLoopbackSendKeyOptIn checks -send-key sends the key to a loopback
// server, in the chosen header form, and records that form.
func TestChatLoopbackSendKeyOptIn(t *testing.T) {
	const key = "SENTINEL-loopback-optin-91d4"
	fake := newChatFake(t, "", nil)
	dir, _, err := runChatOnce(t, fake.URL, func(o *options) { o.key, o.sendKey = key, true }, "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.requests()) == 0 {
		t.Fatal("no requests were made")
	}
	for _, r := range fake.requests() {
		if got := r.Header.Get("Authorization"); got != "Bearer "+key {
			t.Errorf("%s: Authorization = %q, want the bearer key", r.Scenario, got)
		}
	}
	if got := readJSONMap(t, filepath.Join(dir, "summary.json"))["auth"]; got != authBearer {
		t.Errorf("summary auth = %v, want bearer", got)
	}
	assertNoFileContains(t, dir, key)
}

// TestChatSendKeyWithoutKeyRefused checks a live run told to send the key, with
// none set, is refused before any request.
func TestChatSendKeyWithoutKeyRefused(t *testing.T) {
	fake := newChatFake(t, "", nil)
	_, _, err := runChatOnce(t, fake.URL, func(o *options) { o.sendKey = true }, "m")
	if err == nil || !strings.Contains(err.Error(), "no API key set") {
		t.Fatalf("expected a missing-key refusal, got: %v", err)
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("made %d requests, want 0", n)
	}
}

// TestChatKeyUse is the decision table: where the key may go, from the host
// alone. Only opencode.ai gets it unasked; a loopback host gets it only on
// -send-key; any other host is refused unless -send-key is given.
func TestChatKeyUse(t *testing.T) {
	cases := []struct {
		host    string
		sendKey bool
		use     bool
		refused bool
	}{
		{"opencode.ai", false, true, false},
		{"opencode.ai", true, true, false},
		{"OpenCode.AI", false, true, false},
		{"127.0.0.1", false, false, false},
		{"127.0.0.1", true, true, false},
		{"localhost", false, false, false},
		{"localhost", true, true, false},
		{"::1", false, false, false}, // u.Hostname() of http://[::1]:1234
		{"::1", true, true, false},
		{"api.example.com", false, false, true},
		{"api.example.com", true, true, false},
		{"opencode.ai.example.com", false, false, true},
		{"notopencode.ai", false, false, true},
		{"gateway.opencode.ai", false, false, true},
	}
	for _, tc := range cases {
		use, err := chatKeyUse(tc.host, tc.sendKey)
		if (err != nil) != tc.refused || use != tc.use {
			t.Errorf("chatKeyUse(%q, %v) = %v, %v; want use=%v refused=%v", tc.host, tc.sendKey, use, err, tc.use, tc.refused)
		}
		if err != nil && (!strings.Contains(err.Error(), tc.host) || !strings.Contains(err.Error(), "-send-key")) {
			t.Errorf("chatKeyUse(%q): the refusal should name the host and the flag: %v", tc.host, err)
		}
	}
}

// TestChatUnboundHostRefusedBeforeRequest checks a live run with a key held and
// an https host that is not opencode.ai is refused without -send-key, before
// any request and before the output directory exists. The .invalid host never
// resolves, so a request that slipped through would fail rather than reach anything.
func TestChatUnboundHostRefusedBeforeRequest(t *testing.T) {
	out := filepath.Join(t.TempDir(), "run")
	opts := chatOpts("https://api.example.invalid/v1", out, "m")
	opts.key = "SENTINEL-unbound-host-3a8f"
	err := run(context.Background(), opts, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "api.example.invalid") || !strings.Contains(err.Error(), "-send-key") {
		t.Fatalf("expected a refusal naming the host and -send-key, got: %v", err)
	}
	if strings.Contains(err.Error(), opts.key) {
		t.Errorf("the key is in the error: %v", err)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Error("the output directory was created on a refused run")
	}
}

// TestChatOpenCodeHostNeedsKey checks opencode.ai needs no flag but does need a
// key, and is refused before any request without one.
func TestChatOpenCodeHostNeedsKey(t *testing.T) {
	out := filepath.Join(t.TempDir(), "run")
	opts := chatOpts("https://opencode.ai/inference/go/v1", out, "m")
	err := run(context.Background(), opts, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no API key set") {
		t.Fatalf("expected a missing-key refusal, got: %v", err)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Error("the output directory was created on a refused run")
	}
	// A dry run with a key held plans the run and shows the header form.
	opts.run, opts.key = false, "SENTINEL-opencode-dry-12"
	var buf bytes.Buffer
	if err := run(context.Background(), opts, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "auth: bearer") {
		t.Errorf("dry run should show auth: bearer, got:\n%s", buf.String())
	}
}

// TestChatAuthHeader checks the key goes in exactly one header, bearer by
// default and x-api-key on request, on every request including /models. The
// key is sent to loopback here only because -send-key is given.
func TestChatAuthHeader(t *testing.T) {
	const key = "SENTINEL-chat-auth-5d1e"
	cases := []struct{ name, mode, present, absent, value, label string }{
		{"default is bearer", "", "Authorization", "x-api-key", "Bearer " + key, "bearer"},
		{"bearer", authBearer, "Authorization", "x-api-key", "Bearer " + key, "bearer"},
		{"x-api-key", authXAPIKey, "x-api-key", "Authorization", key, "x-api-key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newChatFake(t, "", nil)
			dir, _, err := runChatOnce(t, fake.URL, func(o *options) { o.key, o.auth, o.sendKey = key, tc.mode, true }, "m")
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range fake.requests() {
				if got := r.Header.Get(tc.present); got != tc.value {
					t.Errorf("%s: %s = %q, want %q", r.Scenario, tc.present, got, tc.value)
				}
				if _, ok := r.Header[http.CanonicalHeaderKey(tc.absent)]; ok {
					t.Errorf("%s: %s must be absent", r.Scenario, tc.absent)
				}
			}
			if got := readJSONMap(t, filepath.Join(dir, "summary.json"))["auth"]; got != tc.label {
				t.Errorf("summary auth = %v, want %q", got, tc.label)
			}
			assertNoFileContains(t, dir, key)
		})
	}
}

// TestChatInvalidAuthRefused checks a bad -auth is refused before any request.
func TestChatInvalidAuthRefused(t *testing.T) {
	fake := newChatFake(t, "", nil)
	_, _, err := runChatOnce(t, fake.URL, func(o *options) { o.auth = "basic" }, "m")
	if err == nil || !strings.Contains(err.Error(), "bearer") {
		t.Fatalf("expected an error naming the allowed values, got: %v", err)
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("made %d requests, want 0", n)
	}
}

// TestChatNonLoopbackNoKeyRefused checks a non-loopback base URL that is to
// get the key (-send-key) but has none is refused before any request and before
// the output directory is created.
func TestChatNonLoopbackNoKeyRefused(t *testing.T) {
	// .invalid never resolves, so a request that slipped through would fail
	// loudly rather than reach anything.
	out := filepath.Join(t.TempDir(), "run")
	opts := chatOpts("https://chat.example.invalid/v1", out, "m")
	opts.sendKey = true
	err := run(context.Background(), opts, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no API key set") {
		t.Fatalf("expected a missing-key refusal, got: %v", err)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Error("the output directory was created on a refused run")
	}
}

// ---------------------------------------------------------------------------
// Stop rules and security.
// ---------------------------------------------------------------------------

// TestChatStopStatuses checks 401, 403 and 429 stop the run, on C1 and on C4
// alike, keep what was collected, and stop sending requests.
func TestChatStopStatuses(t *testing.T) {
	cases := []struct {
		status   int
		at       string
		wantReqs int // C0 plus every scenario up to and including the stop
	}{
		{401, scenarioC1, 2},
		{429, scenarioC1, 2},
		{403, scenarioC2, 3},
		{401, scenarioC4, 5},
		{429, scenarioC4, 5},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%d at %s", tc.status, tc.at), func(t *testing.T) {
			fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
				if scenario != tc.at {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":{"message":"nope","type":"auth"}}`)
				return true
			})
			dir, _, err := runChatOnce(t, fake.URL, nil, "m", "second")
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("probe stopped: received %d", tc.status)) {
				t.Fatalf("expected the run to stop on %d, got: %v", tc.status, err)
			}
			if n := len(fake.requests()); n != tc.wantReqs {
				t.Errorf("made %d requests, want %d", n, tc.wantReqs)
			}
			entry := scenarioSummary(t, dir, "m", tc.at)
			if entry["status"] != float64(tc.status) || entry["error"] == nil {
				t.Errorf("the stopping response should be recorded with an error: %v", entry)
			}
		})
	}
}

// TestChatGatewayPolicyErrorStops checks a 400 naming a session error stops
// the run, as in the Messages mode, while a plain 400 does not.
func TestChatGatewayPolicyErrorStops(t *testing.T) {
	respond := func(body string) func(string, http.ResponseWriter, *http.Request) bool {
		return func(scenario string, w http.ResponseWriter, r *http.Request) bool {
			if scenario != scenarioC1 {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_, _ = io.WriteString(w, body)
			return true
		}
	}
	fake := newChatFake(t, "", respond(`{"error":{"type":"MissingSessionID","message":"no session"}}`))
	if _, _, err := runChatOnce(t, fake.URL, nil, "m"); err == nil || !strings.Contains(err.Error(), "gateway error type MissingSessionID") {
		t.Errorf("a session policy 400 should stop the run, got: %v", err)
	}
	fake = newChatFake(t, "", respond(`{"error":{"type":"invalid_request_error","message":"bad body"}}`))
	if _, _, err := runChatOnce(t, fake.URL, nil, "m"); err != nil {
		t.Errorf("a plain 400 should not stop the run, got: %v", err)
	}
}

// TestChatRedirectNotFollowed checks a 3xx is not followed, stops the run, and
// that the Location is shown as a host only.
func TestChatRedirectNotFollowed(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
	}))
	defer target.Close()
	fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
		if scenario != scenarioC1 {
			return false
		}
		http.Redirect(w, r, target.URL+"/secret-path?token=abc", http.StatusFound)
		return true
	})
	dir, out, err := runChatOnce(t, fake.URL, nil, "m")
	if err == nil || !strings.Contains(err.Error(), "redirect to") {
		t.Fatalf("expected the run to stop on a redirect, got: %v", err)
	}
	if n := targetHits.Load(); n != 0 {
		t.Errorf("the redirect was followed (%d hits)", n)
	}
	if n := len(fake.requests()); n != 2 {
		t.Errorf("made %d requests, want 2 (C0, C1)", n)
	}
	for _, shown := range []string{out, err.Error()} {
		if strings.Contains(shown, "secret-path") || strings.Contains(shown, "token=abc") {
			t.Errorf("the Location path or query was printed: %q", shown)
		}
	}
	if got := scenarioSummary(t, dir, "m", scenarioC1)["status"]; got != float64(302) {
		t.Errorf("C1 status = %v, want 302", got)
	}
}

// TestChatSetCookieFiltered checks Set-Cookie is dropped from saved headers.
func TestChatSetCookieFiltered(t *testing.T) {
	fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
		w.Header().Add("Set-Cookie", "session=sekret-cookie-value")
		return false
	})
	dir, _, err := runChatOnce(t, fake.URL, nil, "m")
	if err != nil {
		t.Fatal(err)
	}
	assertNoFileContains(t, dir, "sekret-cookie-value")
}

// TestChatKeyReflectedRefused checks a server that reflects the key into a
// header makes the probe refuse the file, and that neither the error nor the
// terminal output nor any written file shows the key.
func TestChatKeyReflectedRefused(t *testing.T) {
	const key = "SENTINEL-chat-reflect-83ab"
	fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("X-Echo", key)
		return false
	})
	dir, out, err := runChatOnce(t, fake.URL, func(o *options) { o.key = key }, "m")
	if err == nil || !strings.Contains(err.Error(), "contains API key") {
		t.Fatalf("expected a refusal to write, got: %v", err)
	}
	if strings.Contains(err.Error(), key) || strings.Contains(out, key) {
		t.Errorf("the key was shown: err=%q out=%q", err, out)
	}
	assertNoFileContains(t, dir, key)
}

// TestChatKeyInRequestRefused checks the probe will not send a request whose
// body holds the key. A model name is the only operator input that reaches a
// body, so the key is used as the model.
func TestChatKeyInRequestRefused(t *testing.T) {
	const key = "SENTINEL.chat.body.19ff"
	fake := newChatFake(t, "", nil)
	_, _, err := runChatOnce(t, fake.URL, func(o *options) { o.key = key }, key)
	if err == nil || !strings.Contains(err.Error(), "contains API key") {
		t.Fatalf("expected a refusal to send, got: %v", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Errorf("the key is in the error: %v", err)
	}
	for _, r := range fake.requests() {
		if bytes.Contains(r.Body, []byte(key)) {
			t.Errorf("a request carried the key")
		}
	}
}

// ---------------------------------------------------------------------------
// The stream parser.
// ---------------------------------------------------------------------------

// TestParseChatStream covers what the full runs do not: interleaved tool calls,
// invalid arguments, usage that is not in the last chunk, error chunks and
// streams that end without [DONE].
func TestParseChatStream(t *testing.T) {
	t.Run("two tool calls interleaved by index", func(t *testing.T) {
		body := chatSSE(
			chatToolDelta(0, "a", "read_file", `{"path":`),
			chatToolDelta(1, "b", "read_file", `{"path":"x"}`),
			chatToolDelta(0, "", "", `"y"}`),
			chatFinish("tool_calls"),
		)
		p := parseChatStream([]byte(body), "")
		if len(p.ToolCalls) != 2 {
			t.Fatalf("got %d tool calls, want 2", len(p.ToolCalls))
		}
		if p.ToolCalls[0].Arguments != `{"path":"y"}` || !p.ToolCalls[0].ValidJSON || p.ToolCalls[1].Arguments != `{"path":"x"}` || !p.ToolCalls[1].ValidJSON {
			t.Errorf("arguments were not joined by index: %+v", p.ToolCalls)
		}
	})
	t.Run("repeated name is set, not appended", func(t *testing.T) {
		body := chatSSE(chatToolDelta(0, "a", "read_file", `{"a":`), chatToolDelta(0, "a", "read_file", `1}`))
		p := parseChatStream([]byte(body), "")
		if p.ToolCalls[0].Name != "read_file" || p.ToolCalls[0].ID != "a" {
			t.Errorf("name or id doubled: %+v", p.ToolCalls[0])
		}
	})
	t.Run("truncated arguments are invalid JSON", func(t *testing.T) {
		p := parseChatStream([]byte(chatSSE(chatToolDelta(0, "a", "f", `{"path":`), chatFinish("length"))), "")
		if p.ToolCalls[0].ValidJSON || p.FinishReason != "length" {
			t.Errorf("truncated JSON judged valid or finish_reason lost: %+v", p)
		}
	})
	t.Run("empty arguments are invalid JSON", func(t *testing.T) {
		p := parseChatStream([]byte(chatSSE(chatToolDelta(0, "a", "f", ``))), "")
		if p.ToolCalls[0].ValidJSON {
			t.Error("empty arguments judged valid")
		}
	})
	t.Run("usage not in the last chunk", func(t *testing.T) {
		body := chatSSE(chatDelta("content", "hi"), `{"choices":[],"usage":{"total_tokens":3}}`, chatFinish("stop"))
		p := parseChatStream([]byte(body), "")
		if p.UsageAtEnd || p.Usage == nil {
			t.Errorf("usage mid-stream: UsageAtEnd=%v Usage=%v", p.UsageAtEnd, p.Usage)
		}
	})
	t.Run("usage null on every chunk", func(t *testing.T) {
		body := chatSSE(`{"choices":[{"delta":{"content":"hi"}}],"usage":null}`, chatFinish("stop"))
		p := parseChatStream([]byte(body), "")
		if p.UsageAtEnd || p.Usage != nil {
			t.Errorf("null usage counted: %+v", p)
		}
	})
	t.Run("usage on the final chunk with a choice", func(t *testing.T) {
		body := chatSSE(chatDelta("content", "hi"), `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"total_tokens":3}}`)
		if p := parseChatStream([]byte(body), ""); !p.UsageAtEnd {
			t.Error("usage on the last chunk was missed")
		}
	})
	t.Run("both reasoning fields and think tags", func(t *testing.T) {
		body := chatSSE(chatDelta("reasoning_content", "a"), chatDelta("reasoning", "b"), chatDelta("content", "<think>c</think>d"))
		if p := parseChatStream([]byte(body), ""); p.Reasoning != "reasoning_content+reasoning+think-tags" {
			t.Errorf("Reasoning = %q", p.Reasoning)
		}
	})
	t.Run("closing think tag alone is recorded, apart from think-tags", func(t *testing.T) {
		body := chatSSE(chatDelta("content", "Work it out.</thi"), chatDelta("content", "nk>391"), chatFinish("stop"))
		p := parseChatStream([]byte(body), "")
		if p.Reasoning != "think-close-tag" {
			t.Errorf("Reasoning = %q, want think-close-tag", p.Reasoning)
		}
	})
	t.Run("opening think tag alone is think-tags", func(t *testing.T) {
		p := parseChatStream([]byte(chatSSE(chatDelta("content", "<think>unfinished"))), "")
		if p.Reasoning != "think-tags" {
			t.Errorf("Reasoning = %q, want think-tags", p.Reasoning)
		}
	})
	t.Run("null and empty reasoning fields are not reasoning", func(t *testing.T) {
		body := chatSSE(`{"choices":[{"delta":{"content":"x","reasoning_content":null,"reasoning":""}}]}`)
		if p := parseChatStream([]byte(body), ""); p.Reasoning != "none" {
			t.Errorf("Reasoning = %q, want none", p.Reasoning)
		}
	})
	t.Run("error chunk, bad line and missing DONE", func(t *testing.T) {
		body := "data: {\"error\":{\"message\":\"boom\\u0007\",\"type\":\"server_error\"}}\n\ndata: {not json\n\n"
		p := parseChatStream([]byte(body), "")
		if p.Done || len(p.Errors) != 2 {
			t.Fatalf("Done=%v Errors=%v", p.Done, p.Errors)
		}
		if !strings.Contains(p.Errors[0], "stream error (server_error): boom?") {
			t.Errorf("error chunk not described and sanitised: %q", p.Errors[0])
		}
		if !strings.Contains(p.Errors[1], "invalid JSON") {
			t.Errorf("bad line not recorded: %q", p.Errors[1])
		}
	})
	t.Run("string error and non-data lines", func(t *testing.T) {
		body := ": comment\nevent: x\ndata: {\"error\":\"plain text\"}\n\ndata:[DONE]\n"
		p := parseChatStream([]byte(body), "")
		if !p.Done || len(p.Errors) != 1 || !strings.Contains(p.Errors[0], "plain text") {
			t.Errorf("Done=%v Errors=%v", p.Done, p.Errors)
		}
	})
	t.Run("server text is redacted before truncation", func(t *testing.T) {
		const key = "SENTINEL-parse-key-0042"
		body := fmt.Sprintf(`data: {"error":{"message":"bad key %s","type":"auth"}}`+"\n\n", key)
		p := parseChatStream([]byte(body), key)
		if strings.Contains(strings.Join(p.Errors, ";"), key) || !strings.Contains(p.Errors[0], "<redacted>") {
			t.Errorf("key not redacted: %v", p.Errors)
		}
	})
}

// TestChatStreamProblemsMarked checks a 200 whose stream ends without [DONE] or
// carries an error is marked in SUMMARY.md and summary.json, and a response
// that is not a stream is recorded as such, without stopping the run.
func TestChatStreamProblemsMarked(t *testing.T) {
	fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
		switch scenario {
		case scenarioC1:
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: "+chatDelta("content", "x")+"\n\n") // no [DONE]
			return true
		case scenarioC3:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"391"}}]}`)
			return true
		}
		return false
	})
	dir, _, err := runChatOnce(t, fake.URL, nil, "m")
	if err != nil {
		t.Fatal(err)
	}
	if e := fmt.Sprint(scenarioSummary(t, dir, "m", scenarioC1)["error"]); !strings.Contains(e, "without [DONE]") {
		t.Errorf("C1 error = %q", e)
	}
	if e := fmt.Sprint(scenarioSummary(t, dir, "m", scenarioC3)["error"]); !strings.Contains(e, "not an event stream") {
		t.Errorf("C3 error = %q", e)
	}
	md := string(mustReadFile(t, filepath.Join(dir, "SUMMARY.md")))
	if !strings.Contains(md, "200*") {
		t.Errorf("SUMMARY.md should mark 200*, got:\n%s", md)
	}
}

// ---------------------------------------------------------------------------
// Size limits and transport failures.
// ---------------------------------------------------------------------------

// TestChatStoppingBodyCutTo4KB checks the body of a response that stops the run
// is saved cut to 4KB, whatever the status.
func TestChatStoppingBodyCutTo4KB(t *testing.T) {
	big := `{"error":{"message":"` + strings.Repeat("x", 20000) + `","type":"rate_limit"}}`
	for _, status := range []int{429, 401, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
				if scenario != scenarioC1 {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, big)
				return true
			})
			dir, _, err := runChatOnce(t, fake.URL, nil, "m")
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("probe stopped: received %d", status)) {
				t.Fatalf("expected the run to stop on %d, got: %v", status, err)
			}
			saved := mustReadFile(t, filepath.Join(dir, "m", scenarioC1+".sse"))
			if len(saved) != 4096 {
				t.Errorf("saved stopping body is %d bytes, want 4096", len(saved))
			}
			if string(saved) != big[:4096] {
				t.Error("saved stopping body is not the first 4096 bytes of the response")
			}
		})
	}
}

// TestChatBodyReadLimit checks a response over 8MB is read only up to 8MB: the
// saved body is exactly the limit, and the run goes on (the stream simply never
// reached [DONE]). The handler streams its body in a loop rather than holding it.
func TestChatBodyReadLimit(t *testing.T) {
	const limit = 8 * 1024 * 1024
	line := ": " + strings.Repeat("a", 1024*1024-3) + "\n" // 1 MiB per write; SSE comment lines
	fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
		if scenario != scenarioC1 {
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 0; i < 10; i++ { // 10 MiB offered, 2 MiB over the limit
			if _, err := io.WriteString(w, line); err != nil {
				return true // the client stopped reading, as it should
			}
		}
		return true
	})
	dir, _, err := runChatOnce(t, fake.URL, nil, "m")
	if err != nil {
		t.Fatalf("an over-long body should not stop the run: %v", err)
	}
	info, statErr := os.Stat(filepath.Join(dir, "m", scenarioC1+".sse"))
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Size() != limit {
		t.Errorf("saved body is %d bytes, want exactly %d", info.Size(), limit)
	}
	if e := fmt.Sprint(scenarioSummary(t, dir, "m", scenarioC1)["error"]); !strings.Contains(e, "without [DONE]") {
		t.Errorf("the cut stream should be recorded as ending without [DONE], got error %q", e)
	}
}

// TestChatUnparseableLocationIsTransportError checks a 3xx whose Location
// cannot be parsed, which the HTTP client turns into a transport error, stops
// the run with a message that names no part of the Location, and that the
// failure is saved.
func TestChatUnparseableLocationIsTransportError(t *testing.T) {
	const bad = "http://secret-host.example/%zz?token=abc"
	fake := newChatFake(t, "", func(scenario string, w http.ResponseWriter, r *http.Request) bool {
		if scenario != scenarioC1 {
			return false
		}
		w.Header().Set("Location", bad)
		w.WriteHeader(http.StatusFound)
		return true
	})
	dir, out, err := runChatOnce(t, fake.URL, nil, "m")
	if err == nil || !strings.Contains(err.Error(), "request failed for "+scenarioC1) || !strings.Contains(err.Error(), locationUnparseable) {
		t.Fatalf("expected a transport error naming <unparseable>, got: %v", err)
	}
	summary, _ := json.Marshal(scenarioSummary(t, dir, "m", scenarioC1))
	for name, shown := range map[string]string{"error": err.Error(), "output": out, "summary": string(summary)} {
		if strings.Contains(shown, "secret-host") || strings.Contains(shown, "token=abc") {
			t.Errorf("the Location leaked into the %s: %q", name, shown)
		}
	}
	if e := fmt.Sprint(scenarioSummary(t, dir, "m", scenarioC1)["error"]); !strings.Contains(e, locationUnparseable) {
		t.Errorf("the saved failure should say the Location was unparseable, got %q", e)
	}
	if n := len(fake.requests()); n != 2 {
		t.Errorf("made %d requests, want 2 (C0, C1)", n)
	}
}

// ---------------------------------------------------------------------------
// Model names.
// ---------------------------------------------------------------------------

// TestChatModelDirs covers the name-to-directory mapping and what it refuses.
func TestChatModelDirs(t *testing.T) {
	ok := []struct{ model, dir string }{
		{"qwen3:8b", "qwen3_8b"},
		{"lmstudio-community/qwen3-8b", "lmstudio-community_qwen3-8b"},
		{"Plain.name-1_x", "Plain.name-1_x"},
		{"a:b/c", "a_b_c"},
		{"é", "_"},
		{"...", "..."},
	}
	for _, tc := range ok {
		dirs, err := chatModelDirs([]string{tc.model})
		if err != nil || dirs[tc.model] != tc.dir {
			t.Errorf("chatModelDirs(%q) = %v, %v; want dir %q", tc.model, dirs, err, tc.dir)
		}
	}
	refused := []struct {
		name   string
		models []string
		want   string
	}{
		{"empty", []string{""}, "empty model name"},
		{"dot dot", []string{".."}, `".."`},
		{"dot", []string{"."}, `"."`},
		{"global", []string{"_global"}, "_global"},
		{"global any case", []string{"_GLOBAL"}, "_global"},
		{"maps to global", []string{"/global"}, "_global"},
		{"collision after mapping", []string{"qwen3:8b", "qwen3_8b"}, "same output directory"},
		{"collision by case", []string{"Qwen3:8B", "qwen3/8b"}, "same output directory"},
		{"duplicate", []string{"m", "m"}, "same output directory"},
		{"space", []string{"my model"}, "whitespace"},
		{"tab", []string{"a\tb"}, "whitespace"},
		{"newline", []string{"a\nb"}, "whitespace"},
		{"nul", []string{"a\x00b"}, "control"},
		{"escape", []string{"a\x1bb"}, "control"},
		{"unicode space", []string{"a b"}, "whitespace"},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := chatModelDirs(tc.models); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("chatModelDirs(%q): want an error containing %q, got: %v", tc.models, tc.want, err)
			}
		})
	}
}

// TestChatRealModelNames runs with the names real servers report. The request
// carries the exact name; the results go in a sanitised directory; summary.json
// keeps the exact name beside the directory name.
func TestChatRealModelNames(t *testing.T) {
	models := []string{"qwen3:8b", "lmstudio-community/qwen3-8b"}
	wantDirs := map[string]string{"qwen3:8b": "qwen3_8b", "lmstudio-community/qwen3-8b": "lmstudio-community_qwen3-8b"}
	fake := newChatFake(t, "", nil)
	dir, _, err := runChatOnce(t, fake.URL, nil, models...)
	if err != nil {
		t.Fatal(err)
	}

	sent := map[string]bool{}
	for _, r := range fake.requests() {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(r.Body, &req)
		sent[req.Model] = true
	}
	for _, m := range models {
		if !sent[m] {
			t.Errorf("no request carried the exact model name %q (saw %v)", m, sent)
		}
	}

	summary := readJSONMap(t, filepath.Join(dir, "summary.json"))
	listed, _ := summary["model_dirs"].([]interface{})
	if len(listed) != len(models) {
		t.Fatalf("model_dirs = %v, want %d entries", summary["model_dirs"], len(models))
	}
	for i, m := range models {
		entry, _ := listed[i].(map[string]interface{})
		if entry["model"] != m || entry["dir"] != wantDirs[m] {
			t.Errorf("model_dirs[%d] = %v, want model %q dir %q", i, entry, m, wantDirs[m])
		}
		// The files are under the directory name, and results are keyed by the exact name.
		mustReadFile(t, filepath.Join(dir, wantDirs[m], scenarioC1+".sse"))
		if results, _ := summary["results"].(map[string]interface{}); results[m] == nil {
			t.Errorf("summary results lack the exact model name %q", m)
		}
	}
}

// TestChatBadModelNamesRefusedBeforeRequest checks a name that cannot be mapped
// safely is refused, live or dry, with no request and no output directory.
func TestChatBadModelNamesRefusedBeforeRequest(t *testing.T) {
	fake := newChatFake(t, "", nil)
	for _, models := range [][]string{{".."}, {"qwen3:8b", "qwen3_8b"}, {"a b"}, {"_global"}} {
		for _, live := range []bool{true, false} {
			out := filepath.Join(t.TempDir(), "run")
			opts := chatOpts(fake.URL, out, models...)
			opts.run = live
			if err := run(context.Background(), opts, io.Discard); err == nil {
				t.Errorf("models %q run=%v: expected a refusal", models, live)
			}
			if _, statErr := os.Stat(out); statErr == nil {
				t.Errorf("models %q: the output directory was created", models)
			}
		}
	}
	if n := len(fake.requests()); n != 0 {
		t.Errorf("made %d requests, want 0", n)
	}
}

// TestChatToolsDefinition checks the C2 tool is the Messages S2 tool in OpenAI
// format, so the two modes ask for the same thing.
func TestChatToolsDefinition(t *testing.T) {
	tools := chatToolsDefinition()
	s2 := getS2ToolsDefinition()
	if len(tools) != len(s2) || len(tools) != 1 {
		t.Fatalf("got %d tools, want 1", len(tools))
	}
	fn := tools[0]["function"].(map[string]interface{})
	if tools[0]["type"] != "function" || fn["name"] != s2[0]["name"] || fn["description"] != s2[0]["description"] {
		t.Errorf("tool does not match S2's: %v", tools[0])
	}
}

// TestOllamaConstructedFixtures runs the constructed Ollama fixtures (built from
// Ollama's documentation, not recorded; see the README beside them) through the
// parser, and asserts only what that README says the files show.
func TestOllamaConstructedFixtures(t *testing.T) {
	dirs, err := chatModelDirs([]string{"qwen3:8b"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("..", "..", "testdata", "probe", "ollama", "constructed", dirs["qwen3:8b"])

	text := parseChatStream(mustReadFile(t, filepath.Join(dir, scenarioC1+".sse")), "")
	if text.Chunks != 2 || text.TextLen == 0 || len(text.Errors) != 0 {
		t.Errorf("C1: want 2 chunks, text and no errors, got %+v", text)
	}

	tool := parseChatStream(mustReadFile(t, filepath.Join(dir, scenarioC2+".sse")), "")
	if len(tool.ToolCalls) != 1 || tool.ToolCalls[0].Name != "get_current_weather" || !tool.ToolCalls[0].ValidJSON {
		t.Errorf("C2: want one get_current_weather call with valid JSON arguments, got %+v", tool.ToolCalls)
	}

	// The docs show no reasoning form for this endpoint, so the file has none.
	reasoning := parseChatStream(mustReadFile(t, filepath.Join(dir, scenarioC3+".sse")), "")
	if reasoning.TextLen == 0 || reasoning.Reasoning != "none" || reasoning.ReasoningLen != 0 {
		t.Errorf("C3: want text and no reasoning, got %+v", reasoning)
	}

	if got := string(mustReadFile(t, filepath.Join(dir, scenarioC4+".status"))); got != "404\n" {
		t.Errorf("C4 status = %q, want 404", got)
	}
	if errs := parseChatBodyError(mustReadFile(t, filepath.Join(dir, scenarioC4+".sse")), ""); len(errs) != 1 {
		t.Errorf("C4: want one error from the body, got %v", errs)
	}
}
