package main

// This file holds the -api openai-chat mode: a probe of an OpenAI Chat
// Completions endpoint (LM Studio, Ollama, a gateway). It reuses the Messages
// mode's helpers for everything that is not format-specific: auth, redaction,
// sanitising, session IDs, header filtering and the guarded file writer. Only
// the scenarios, the stream parser and the summary are new.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

// API formats accepted by -api.
const (
	apiMessages = "anthropic-messages"
	apiChat     = "openai-chat"
)

// chatNoSuchModel is the model name C4 sends to provoke an error response.
const chatNoSuchModel = "kirsch-probe-no-such-model"

// Chat scenario names. C0 is the model listing; C1 to C3 are streams that are
// checked for usage at the end; C4 expects an error.
const (
	scenarioC0 = "C0-models"
	scenarioC1 = "C1-text"
	scenarioC2 = "C2-tool-call"
	scenarioC3 = "C3-reasoning"
	scenarioC4 = "C4-error"
)

// chatScenarioNames lists the per-model scenarios in run order.
var chatScenarioNames = []string{scenarioC1, scenarioC2, scenarioC3, scenarioC4}

// resolveAPI returns the effective API format: the empty value means the
// default, apiMessages. Any other value than the two formats is an error naming
// the allowed values.
func resolveAPI(api string) (string, error) {
	switch api {
	case "", apiMessages:
		return apiMessages, nil
	case apiChat:
		return apiChat, nil
	}
	return "", fmt.Errorf("invalid -api %q: allowed values are %q and %q", api, apiMessages, apiChat)
}

// resolveChatAuth returns the effective auth mode for chat mode: the empty
// value means bearer, the OpenAI convention. Otherwise it is resolveAuth.
func resolveChatAuth(auth string) (string, error) {
	if auth == "" {
		return authBearer, nil
	}
	return resolveAuth(auth)
}

// defaultChatOutDir is the default output directory for a chat run of the
// target name started at now: testdata/probe/<name>/<YYYY-MM-DDTHHMMZ> in UTC.
func defaultChatOutDir(name string, now time.Time) string {
	return filepath.Join("testdata", "probe", name, now.UTC().Format("2006-01-02T1504Z"))
}

// chatToolsDefinition returns the tool of the Messages mode's S2, in OpenAI
// `tools` format: the same name, description and schema, wrapped as a function.
func chatToolsDefinition() []map[string]interface{} {
	var tools []map[string]interface{}
	for _, t := range getS2ToolsDefinition() {
		tools = append(tools, map[string]interface{}{
			"type": "function",
			"function": map[string]interface{}{
				"name":        t["name"],
				"description": t["description"],
				"parameters":  t["input_schema"],
			},
		})
	}
	return tools
}

// chatRequest builds a streaming Chat Completions request body. Every
// streaming scenario asks for usage in the final chunk.
func chatRequest(model, prompt string, maxTokens int, tools []map[string]interface{}) map[string]interface{} {
	req := map[string]interface{}{
		"model":          model,
		"max_tokens":     maxTokens,
		"messages":       []map[string]interface{}{{"role": "user", "content": prompt}},
		"stream":         true,
		"stream_options": map[string]interface{}{"include_usage": true},
	}
	if tools != nil {
		req["tools"] = tools
	}
	return req
}

// buildChatScenarios constructs the chat scenarios: C0 once, then C1 to C4 for
// each model. C4 is C1's request with a model that does not exist.
func buildChatScenarios(models []string) []Scenario {
	scenarios := []Scenario{{
		Scenario: scenarioC0,
		Method:   "GET",
		Path:     "/models",
	}}
	const path = "/chat/completions"
	for _, model := range models {
		textPrompt := "Reply with exactly the word: pong"
		scenarios = append(scenarios,
			Scenario{
				Model: model, Scenario: scenarioC1, Method: "POST", Path: path,
				Request: chatRequest(model, textPrompt, 256, nil),
			},
			Scenario{
				Model: model, Scenario: scenarioC2, Method: "POST", Path: path,
				Request: chatRequest(model, getS2UserMessage(), 512, chatToolsDefinition()),
			},
			Scenario{
				Model: model, Scenario: scenarioC3, Method: "POST", Path: path,
				Request: chatRequest(model, "What is 17 × 23? Answer briefly.", 1024, nil),
			},
			Scenario{
				Model: model, Scenario: scenarioC4, Method: "POST", Path: path,
				Request: chatRequest(chatNoSuchModel, textPrompt, 256, nil),
			},
		)
	}
	return scenarios
}

// chatToolCall is one tool call assembled from stream deltas.
type chatToolCall struct {
	Index     int
	ID        string
	Name      string
	Arguments string // joined from the deltas by index; never written to the summary
	ValidJSON bool   // Arguments is non-empty and valid JSON
}

// chatParsed is what the probe records about one Chat Completions response.
// Every string in it that the server controls is redacted and sanitised.
type chatParsed struct {
	Chunks       int
	Done         bool   // a `data: [DONE]` line was seen
	FinishReason string // last non-empty finish_reason
	TextLen      int    // bytes of delta.content, think text included
	ToolCalls    []chatToolCall
	// Reasoning is the reasoning form seen: reasoning_content, reasoning,
	// think-tags (<think> in the content, with or without </think>),
	// think-close-tag (only </think> in the content), joined with "+" if
	// several, or "none".
	Reasoning    string
	ReasoningLen int                    // bytes of reasoning_content and reasoning text
	UsageAtEnd   bool                   // the last chunk before [DONE] carries usage
	Usage        map[string]interface{} // the last usage object seen, if any
	Errors       []string
}

// chatChunk is the part of a Chat Completions chunk the probe reads. Pointer
// fields tell "absent or null" from "empty".
type chatChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta struct {
			Content          *string `json:"content"`
			ReasoningContent *string `json:"reasoning_content"`
			Reasoning        *string `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage map[string]interface{} `json:"usage"`
}

// describeChatError turns an `error` value, an object or a bare string, into
// one sanitised line. The key is redacted before the text is truncated.
func describeChatError(raw json.RawMessage, where, key string) string {
	safe := func(s string, n int) string { return sanitize(redactKey(s, key), n) }
	var obj struct {
		Message string      `json:"message"`
		Type    string      `json:"type"`
		Code    interface{} `json:"code"`
	}
	if json.Unmarshal(raw, &obj) == nil && (obj.Message != "" || obj.Type != "" || obj.Code != nil) {
		kind := obj.Type
		if kind == "" && obj.Code != nil {
			kind = fmt.Sprint(obj.Code)
		}
		return fmt.Sprintf("%s error (%s): %s", where, safe(kind, 100), safe(obj.Message, 500))
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return fmt.Sprintf("%s error: %s", where, safe(s, 500))
	}
	return fmt.Sprintf("%s error: %s", where, safe(string(raw), 500))
}

// hasChatError reports whether an `error` field holds a value (not absent, not null).
func hasChatError(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// parseChatStream parses an SSE body of Chat Completions chunks: `data:` lines
// of JSON, ended by `data: [DONE]`. Lines that are not `data:` are ignored. A
// line that does not decode is recorded in Errors, not fatal.
func parseChatStream(body []byte, key string) *chatParsed {
	res := &chatParsed{}
	safe := func(s string, n int) string { return sanitize(redactKey(s, key), n) }
	toolCalls := make(map[int]*chatToolCall)
	var content strings.Builder
	var seenContent, seenReasoningContent, seenReasoning bool
	lastHadUsage := false

	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
		if payload == "[DONE]" {
			res.Done = true
			continue
		}
		var chunk chatChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			res.Errors = append(res.Errors, "data line: invalid JSON: "+safe(err.Error(), 200))
			continue
		}
		res.Chunks++
		if hasChatError(chunk.Error) {
			res.Errors = append(res.Errors, describeChatError(chunk.Error, "stream", key))
		}
		lastHadUsage = chunk.Usage != nil
		if chunk.Usage != nil {
			res.Usage = chunk.Usage
		}
		for _, choice := range chunk.Choices {
			d := choice.Delta
			if d.Content != nil && *d.Content != "" {
				seenContent = true
				content.WriteString(*d.Content)
			}
			if d.ReasoningContent != nil && *d.ReasoningContent != "" {
				seenReasoningContent = true
				res.ReasoningLen += len(*d.ReasoningContent)
			}
			if d.Reasoning != nil && *d.Reasoning != "" {
				seenReasoning = true
				res.ReasoningLen += len(*d.Reasoning)
			}
			for _, tc := range d.ToolCalls {
				call := toolCalls[tc.Index]
				if call == nil {
					call = &chatToolCall{Index: tc.Index}
					toolCalls[tc.Index] = call
				}
				// The id and name arrive once, though some servers repeat them
				// on every delta: set, never append. Arguments are appended.
				if tc.ID != "" {
					call.ID = tc.ID
				}
				if tc.Function.Name != "" {
					call.Name = tc.Function.Name
				}
				call.Arguments += tc.Function.Arguments
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				res.FinishReason = *choice.FinishReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		res.Errors = append(res.Errors, "reading stream: "+safe(err.Error(), 200))
	}

	text := content.String()
	res.TextLen = len(text)
	// Think tags can straddle chunks, so they are looked for in the joined text.
	// Some servers open the think block in the prompt template, so the stream
	// carries only </think>: that is recorded apart, as think-close-tag.
	hasOpen := seenContent && strings.Contains(text, "<think>")
	hasClose := seenContent && strings.Contains(text, "</think>")
	var forms []string
	if seenReasoningContent {
		forms = append(forms, "reasoning_content")
	}
	if seenReasoning {
		forms = append(forms, "reasoning")
	}
	switch {
	case hasOpen:
		forms = append(forms, "think-tags")
	case hasClose:
		forms = append(forms, "think-close-tag")
	}
	res.Reasoning = "none"
	if len(forms) > 0 {
		res.Reasoning = strings.Join(forms, "+")
	}
	res.UsageAtEnd = lastHadUsage
	res.FinishReason = safe(res.FinishReason, 50)

	indexes := make([]int, 0, len(toolCalls))
	for i := range toolCalls {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	for _, i := range indexes {
		call := toolCalls[i]
		call.ValidJSON = call.Arguments != "" && json.Valid([]byte(call.Arguments))
		call.ID = safe(call.ID, 100)
		call.Name = safe(call.Name, 100)
		res.ToolCalls = append(res.ToolCalls, *call)
	}
	return res
}

// parseChatBodyError reads the `error` object of a JSON response body, if
// there is one. A body that is not a JSON object yields nothing.
func parseChatBodyError(body []byte, key string) []string {
	var b struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &b) != nil || !hasChatError(b.Error) {
		return nil
	}
	return []string{describeChatError(b.Error, "response", key)}
}

// chatRun runs the chat scenarios on a Prober, keeping what it parsed beside
// the Prober's results, which hold the raw responses.
type chatRun struct {
	*Prober
	parsed map[string]*chatParsed // model + "\x00" + scenario -> parsed response
}

// parsedKey is the key of a response in chatRun.parsed.
func parsedKey(model, scenario string) string { return model + "\x00" + scenario }

// exchange sends one scenario's request and reads the whole response. The
// response is saved and printed on a transport, read or close failure, and the
// failure is returned as the second value; otherwise the response is returned
// unsaved, for the caller to parse and save.
func (c *chatRun) exchange(ctx context.Context, sc *Scenario, session string, body []byte, stdout io.Writer) (*Response, error) {
	p := c.Prober
	reqCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	req, err := newRequest(reqCtx, sc, p.opts, session, body)
	if err != nil {
		cancel()
		return nil, err
	}

	start := time.Now()
	resp, err := p.client.Do(req)
	ttfb := time.Since(start)
	respObj := &Response{RequestBody: body, Session: session}

	if err != nil {
		cancel()
		// Transport errors can embed server-derived text, so they are sanitised.
		msg := p.safe(err.Error(), 300)
		if strings.Contains(err.Error(), "failed to parse Location header") {
			msg = "redirect not followed, Location host: " + locationUnparseable
		}
		respObj.Error = msg
		p.saveResponse(sc, respObj)
		if _, perr := fmt.Fprintf(stdout, "✗ %s %s (error: %s)\n", sc.Model, sc.Scenario, msg); perr != nil {
			return nil, perr
		}
		return nil, fmt.Errorf("request failed for %s: %s", sc.Scenario, msg)
	}

	respObj.Status = resp.StatusCode
	respObj.Headers = filterHeaders(resp.Header)
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	elapsed := time.Since(start)
	closeErr := resp.Body.Close()
	cancel()
	respObj.Time = elapsed
	respObj.TTFBMS = int(ttfb.Milliseconds())
	respObj.TotalMS = int(elapsed.Milliseconds())
	respObj.Body = data

	if err == nil && closeErr != nil {
		err = fmt.Errorf("closing response body: %v", closeErr)
	} else if err != nil {
		err = fmt.Errorf("reading response body: %v", err)
	}
	if err != nil {
		msg := p.safe(err.Error(), 300)
		respObj.Error = msg
		p.saveResponse(sc, respObj)
		if _, perr := fmt.Fprintf(stdout, "✗ %s %s (read error)\n", sc.Model, sc.Scenario); perr != nil {
			return nil, perr
		}
		return nil, fmt.Errorf("%s for %s failed", msg, sc.Scenario)
	}
	return respObj, nil
}

// newRequest builds the HTTP request for a chat scenario: identity headers,
// and the key in the chosen auth header only when opts.keySent is set. With it
// unset no auth header is sent, whatever key is held in opts.key.
func newRequest(ctx context.Context, sc *Scenario, opts options, session string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, sc.Method, opts.baseURL+sc.Path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set(sessionHeader, session)
	key := ""
	if opts.keySent {
		key = opts.key
	}
	setAuth(req, opts.auth, key) // an empty key sends no auth header
	return req, nil
}

// runScenarios executes every planned scenario in order, saving each response
// before it checks the stop rules. A stop returns an error; results so far stay.
func (c *chatRun) runScenarios(ctx context.Context, stdout io.Writer) error {
	p := c.Prober
	for _, model := range p.opts.models {
		p.results[model] = make(map[string]*Response)
	}
	p.results["_global"] = make(map[string]*Response)

	for i := range p.scenarios {
		sc := &p.scenarios[i]
		if i > 0 {
			select {
			case <-time.After(p.opts.pause):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		session, err := p.sessionFor(sc)
		if err != nil {
			return err
		}

		var body []byte
		if sc.Request != nil {
			if body, err = json.Marshal(sc.Request); err != nil {
				return fmt.Errorf("marshaling request for %s: %v", sc.Scenario, err)
			}
			if p.opts.key != "" && bytes.Contains(body, []byte(p.opts.key)) {
				return fmt.Errorf("refusing to send request for %s: contains API key", sc.Scenario)
			}
		}

		respObj, err := c.exchange(ctx, sc, session, body, stdout)
		if err != nil {
			return err
		}

		if sc.Method == "POST" {
			c.parseResponse(sc, respObj)
		}
		p.saveResponse(sc, respObj)

		note := ""
		if respObj.Error != "" {
			note = " (stream error)"
		}
		if _, err := fmt.Fprintf(stdout, "✓ %d %s %s (%.1fs)%s\n", respObj.Status, sc.Model, sc.Scenario, respObj.Time.Seconds(), note); err != nil {
			return err
		}

		if stop := c.stopRule(sc, respObj); stop != nil {
			return stop
		}
	}
	return nil
}

// parseResponse parses a chat response into c.parsed and records any problem
// in respObj.Error. A 2xx must be an event stream; any other response is only
// searched for an `error` object, so C4's expected 4xx is recorded, not raised.
func (c *chatRun) parseResponse(sc *Scenario, respObj *Response) {
	var parsed *chatParsed
	isStream := isEventStream(respObj.Headers.Get("Content-Type")) || bytes.HasPrefix(bytes.TrimSpace(respObj.Body), []byte("data:"))
	switch {
	case isStream:
		parsed = parseChatStream(respObj.Body, c.opts.key)
		if respObj.Status >= 200 && respObj.Status < 300 && !parsed.Done {
			parsed.Errors = append(parsed.Errors, "stream ended without [DONE]")
		}
	default:
		parsed = &chatParsed{Reasoning: "none", Errors: parseChatBodyError(respObj.Body, c.opts.key)}
		if respObj.Status >= 200 && respObj.Status < 300 {
			parsed.Errors = append(parsed.Errors, "response is not an event stream")
		}
	}
	c.parsed[parsedKey(sc.Model, sc.Scenario)] = parsed
	if len(parsed.Errors) > 0 {
		respObj.Error = strings.Join(parsed.Errors, "; ")
	}
}

// stopRule returns the error that stops the run after a response, or nil. The
// run stops on any 3xx (never followed), 401, 403 and 429, and on a 400 that
// names a gateway policy error. Any other 4xx, C4's 404 included, does not stop
// it. The stopping body is truncated to 4KB and the cause recorded on respObj.
func (c *chatRun) stopRule(sc *Scenario, respObj *Response) error {
	p := c.Prober
	status := respObj.Status
	isRedirect := status >= 300 && status < 400
	policyType, isPolicy := isGatewayPolicyError(status, respObj.Body)
	if !isRedirect && !isPolicy && status != 429 && status != 401 && status != 403 {
		return nil
	}
	if len(respObj.Body) > 4096 {
		respObj.Body = respObj.Body[:4096]
	}
	switch {
	case isRedirect:
		host := redirectHost(respObj.Headers.Get("Location"), p.opts.key)
		respObj.Error = fmt.Sprintf("received %d response, Location host: %s", status, host)
		p.saveResponse(sc, respObj)
		return fmt.Errorf("probe stopped: received %d response for %s, redirect to %s", status, sc.Scenario, host)
	case isPolicy:
		t := p.safe(policyType, 100)
		respObj.Error = fmt.Sprintf("received %d response, gateway error type: %s", status, t)
		p.saveResponse(sc, respObj)
		return fmt.Errorf("probe stopped: received %d response for %s, gateway error type %s", status, sc.Scenario, t)
	}
	respObj.Error = fmt.Sprintf("received %d response", status)
	p.saveResponse(sc, respObj)
	return fmt.Errorf("probe stopped: received %d response for %s", status, sc.Scenario)
}

// chatAuthLabel is what summary.json and the plan header record as the auth
// mode: "none" when no key will be sent, otherwise the header mode. Never the key.
func chatAuthLabel(opts options) string {
	if !opts.keySent {
		return "none"
	}
	return opts.auth
}

// chatOpenCodeHost is the one host that receives the key without -send-key.
const chatOpenCodeHost = "opencode.ai"

// chatKeyUse decides, from the base URL's hostname alone, whether the key
// belongs in this run's requests. The key is bound to where it was issued:
//   - a literal loopback host: only when sendKey is set;
//   - the host opencode.ai exactly (compared case-insensitively, as DNS is):
//     always, and a key is then required;
//   - any other host: an error unless sendKey is set, then yes.
//
// use reports that the key is to be sent (so one must be set). The error names
// the host and the flag. No other variable or flag changes the outcome.
func chatKeyUse(host string, sendKey bool) (use bool, err error) {
	switch {
	case isLoopbackHost(host):
		return sendKey, nil
	case strings.EqualFold(host, chatOpenCodeHost):
		return true, nil
	case sendKey:
		return true, nil
	}
	return false, fmt.Errorf("refusing to send the API key to host %s: it is not %s or a loopback host; pass -send-key to send it there anyway", host, chatOpenCodeHost)
}

// chatModelDirs maps each model name to the directory that holds its results,
// and refuses a list that cannot be mapped safely. The exact name is what the
// request carries (servers use names such as qwen3:8b and publisher/model); on
// disk, every character other than ASCII letters, digits, '.', '-' and '_'
// becomes '_'. Refused: an empty name; a control character or whitespace; a
// directory named _global (reserved for C0) or . or ..; and two names that
// map to the same directory, compared case-insensitively because macOS and
// Windows filesystems are. The map is keyed by the exact name.
func chatModelDirs(models []string) (map[string]string, error) {
	dirs := make(map[string]string, len(models))
	owner := make(map[string]string) // folded directory name -> the model that took it
	for _, model := range models {
		if model == "" {
			return nil, fmt.Errorf("empty model name")
		}
		var b strings.Builder
		for _, ch := range model {
			switch {
			case unicode.IsControl(ch) || unicode.IsSpace(ch):
				return nil, fmt.Errorf("invalid model name: %q (contains a control or whitespace character)", model)
			case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == '_':
				b.WriteRune(ch)
			default:
				b.WriteByte('_')
			}
		}
		dir := b.String()
		if strings.EqualFold(dir, "_global") {
			return nil, fmt.Errorf("invalid model name: %q (maps to _global, reserved for the C0 output directory)", model)
		}
		if dir == "." || dir == ".." {
			return nil, fmt.Errorf("invalid model name: %q (maps to the directory name %q)", model, dir)
		}
		folded := strings.ToLower(dir)
		if prev, ok := owner[folded]; ok {
			return nil, fmt.Errorf("models %q and %q map to the same output directory %q (compared case-insensitively)", prev, model, dir)
		}
		owner[folded] = model
		dirs[model] = dir
	}
	return dirs, nil
}

// runChat is the -api openai-chat mode of runProbe. It validates everything
// before the first request, prints the plan on a dry run, and otherwise runs
// the scenarios and writes the results, including after a stop.
func runChat(ctx context.Context, opts options, stdout io.Writer) error {
	auth, err := resolveChatAuth(opts.auth)
	if err != nil {
		return err
	}
	opts.auth = auth

	// Chat mode takes no defaults for what to talk to: a forgotten flag must
	// not send a probe to the OpenCode gateway.
	switch {
	case opts.baseURL == "":
		return fmt.Errorf("-base-url is required with -api %s", apiChat)
	case len(opts.models) == 0:
		return fmt.Errorf("-models is required with -api %s", apiChat)
	case opts.name == "":
		return fmt.Errorf("-name is required with -api %s", apiChat)
	}
	opts.baseURL = strings.TrimRight(opts.baseURL, "/")
	if err := validateBaseURL(opts.baseURL); err != nil {
		return err
	}
	if err := validateModelName(opts.name); err != nil {
		return fmt.Errorf("invalid -name: %w", err)
	}
	// Chat mode accepts the names real servers use (qwen3:8b, publisher/model);
	// dirs maps each to the directory its results go in.
	dirs, err := chatModelDirs(opts.models)
	if err != nil {
		return err
	}

	// The key is bound to where it was issued (see chatKeyUse). A host that may
	// not have it is refused here, in a dry run too, before any request. When
	// the key is to be sent a live run needs one; a loopback host otherwise
	// gets no auth header even if a key is in the environment.
	u, err := url.Parse(opts.baseURL)
	if err != nil {
		return fmt.Errorf("invalid base_url: %v", err)
	}
	useKey, err := chatKeyUse(u.Hostname(), opts.sendKey)
	if err != nil {
		return err
	}
	if opts.run && useKey && opts.key == "" {
		return fmt.Errorf("no API key set; set one of: KIRSCH_OPENCODE_API_KEY, OPENCODE_API_KEY (the key is sent to %s)", u.Hostname())
	}
	opts.keySent = useKey && opts.key != ""

	if opts.outDir == "" {
		opts.outDir = defaultChatOutDir(opts.name, time.Now())
	}
	if opts.run {
		if err := checkOutDirFree(opts.outDir); err != nil {
			return err
		}
	}

	c := &chatRun{Prober: NewProber(opts), parsed: make(map[string]*chatParsed)}
	c.scenarios = buildChatScenarios(opts.models)
	label := chatAuthLabel(opts)

	if !opts.run {
		if _, err := fmt.Fprintf(stdout, "Planned %d requests (api: %s, name: %s, auth: %s):\n", len(c.scenarios), apiChat, opts.name, label); err != nil {
			return err
		}
		for i, s := range c.scenarios {
			model := s.Model
			if model == "" {
				model = "_global"
			}
			if _, err := fmt.Fprintf(stdout, "  %2d. %-15s %-20s %s %s\n", i+1, model, s.Scenario, s.Method, s.Path); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(stdout, "Total: %d requests\n", len(c.scenarios))
		return err
	}

	runErr := c.runScenarios(ctx, stdout)
	if writeErr := writeChatResults(opts, label, u.Host, dirs, c.scenarios, c.Results(), c.parsed); writeErr != nil {
		return errors.Join(runErr, fmt.Errorf("writing results: %w", writeErr))
	}
	if _, err := fmt.Fprint(stdout, generateChatSummaryMarkdown(opts.name, label, opts.models, c.Results(), c.parsed)); err != nil {
		return errors.Join(runErr, fmt.Errorf("printing summary: %w", err))
	}
	return runErr
}

// chatScenarioSummary is one scenario's entry in summary.json.
func chatScenarioSummary(resp *Response, parsed *chatParsed) map[string]interface{} {
	entry := map[string]interface{}{"status": resp.Status}
	if resp.Session != "" {
		entry["session"] = resp.Session
	}
	if resp.Error != "" {
		entry["error"] = resp.Error
	}
	if parsed == nil {
		return entry
	}
	entry["ttfb_ms"] = resp.TTFBMS
	entry["total_ms"] = resp.TotalMS
	entry["done"] = parsed.Done
	entry["finish_reason"] = parsed.FinishReason
	entry["text_len"] = parsed.TextLen
	entry["reasoning"] = parsed.Reasoning
	entry["reasoning_len"] = parsed.ReasoningLen
	entry["usage_at_end"] = parsed.UsageAtEnd
	if parsed.Usage != nil {
		entry["usage"] = parsed.Usage
	}
	calls := []map[string]interface{}{}
	for _, tc := range parsed.ToolCalls {
		calls = append(calls, map[string]interface{}{
			"index":                tc.Index,
			"id":                   tc.ID,
			"name":                 tc.Name,
			"arguments_len":        len(tc.Arguments),
			"arguments_valid_json": tc.ValidJSON,
		})
	}
	entry["tool_calls"] = calls
	return entry
}

// writeChatResults saves a chat run in the layout of WriteResults: per
// scenario .request.json, .sse, .headers.json, .status and .session, with C0
// under _global/, and summary.json and SUMMARY.md at the top. Every file goes
// through writeFile, which refuses one that holds the key. summary.json records
// the api, the target name, the base URL host and the auth label; never the key.
// dirs maps each model name to its directory under the output directory
// (chatModelDirs); summary.json's model_dirs lists each name with its directory,
// and its results stay keyed by the exact model name.
func writeChatResults(opts options, authLabel, host string, dirs map[string]string, scenarios []Scenario, results map[string]map[string]*Response, parsed map[string]*chatParsed) error {
	if err := writeChatDir(filepath.Join(opts.outDir, "_global"), results["_global"], opts.key); err != nil {
		return err
	}
	modelSummaries := make(map[string]map[string]interface{})
	modelDirs := []map[string]string{}
	for _, model := range opts.models {
		modelDirs = append(modelDirs, map[string]string{"model": model, "dir": dirs[model]})
		if len(results[model]) == 0 {
			continue
		}
		if err := writeChatDir(filepath.Join(opts.outDir, dirs[model]), results[model], opts.key); err != nil {
			return err
		}
		modelSummaries[model] = make(map[string]interface{})
		for name, resp := range results[model] {
			modelSummaries[model][name] = chatScenarioSummary(resp, parsed[parsedKey(model, name)])
		}
	}

	summary := map[string]interface{}{
		"api":        apiChat,
		"name":       opts.name,
		"base_host":  host,
		"auth":       authLabel,
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
		"models":     len(opts.models),
		"model_dirs": modelDirs,
		"scenarios":  len(scenarios),
		"results":    modelSummaries,
	}
	summaryJSON, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling summary: %v", err)
	}
	if err := writeFile(filepath.Join(opts.outDir, "summary.json"), summaryJSON, opts.key); err != nil {
		return err
	}
	md := generateChatSummaryMarkdown(opts.name, authLabel, opts.models, results, parsed)
	return writeFile(filepath.Join(opts.outDir, "SUMMARY.md"), []byte(md), opts.key)
}

// writeChatDir writes the files of every response in one directory, creating
// it. An empty set of responses writes nothing and creates nothing.
func writeChatDir(dir string, responses map[string]*Response, key string) error {
	if len(responses) == 0 {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("creating directory %s: %v", dir, err)
	}
	names := make([]string, 0, len(responses))
	for name := range responses {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		resp := responses[name]
		if resp.RequestBody != nil {
			if err := writeFile(filepath.Join(dir, name+".request.json"), resp.RequestBody, key); err != nil {
				return err
			}
		}
		if err := writeFile(filepath.Join(dir, name+".status"), []byte(fmt.Sprintf("%d\n", resp.Status)), key); err != nil {
			return err
		}
		headersJSON, err := json.MarshalIndent(resp.Headers, "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling headers: %v", err)
		}
		if err := writeFile(filepath.Join(dir, name+".headers.json"), headersJSON, key); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(dir, name+".sse"), resp.Body, key); err != nil {
			return err
		}
		if err := writeSession(dir, name, resp.Session, key); err != nil {
			return err
		}
	}
	return nil
}

// generateChatSummaryMarkdown renders SUMMARY.md: a status table, then, for
// C1 to C3, what each stream carried. A status shown as `200*` is a 200 whose
// stream carried a problem; the detail is in summary.json.
func generateChatSummaryMarkdown(name, authLabel string, models []string, results map[string]map[string]*Response, parsed map[string]*chatParsed) string {
	var buf bytes.Buffer
	hasStreamError := false
	fmt.Fprintf(&buf, "# Chat Completions Probe Results (name: %s, auth: %s)\n\n", name, authLabel)
	buf.WriteString("| Model | C1 | C2 | C3 | C4 |\n|-------|----|----|----|----|\n")
	for _, model := range models {
		fmt.Fprintf(&buf, "| %s", model)
		for _, sc := range chatScenarioNames {
			resp, ok := results[model][sc]
			switch {
			case !ok:
				buf.WriteString(" | -")
			case resp.Status == 200 && resp.Error != "":
				fmt.Fprintf(&buf, " | %d*", resp.Status)
				hasStreamError = true
			default:
				fmt.Fprintf(&buf, " | %d", resp.Status)
			}
		}
		buf.WriteString(" |\n")
	}
	if hasStreamError {
		buf.WriteString("\n\\* 200 response whose stream carried an error or an undecodable line; see `error` in summary.json.\n")
	}

	buf.WriteString("\n| Model | Scenario | finish_reason | text_len | tool calls | reasoning | usage at end |\n")
	buf.WriteString("|-------|----------|---------------|----------|------------|-----------|--------------|\n")
	for _, model := range models {
		for _, sc := range chatScenarioNames[:3] {
			p := parsed[parsedKey(model, sc)]
			if p == nil {
				continue
			}
			calls := fmt.Sprintf("%d", len(p.ToolCalls))
			for _, tc := range p.ToolCalls {
				if !tc.ValidJSON {
					calls += " (invalid JSON)"
					break
				}
			}
			fmt.Fprintf(&buf, "| %s | %s | %s | %d | %s | %s | %v |\n", model, sc, p.FinishReason, p.TextLen, calls, p.Reasoning, p.UsageAtEnd)
		}
	}
	return buf.String()
}
