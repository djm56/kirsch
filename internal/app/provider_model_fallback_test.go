package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/provider/anthropic"
	"github.com/djm56/kirsch/internal/telemetry"
)

// scriptProvider is a provider.Provider that sends a fixed list of events and
// then returns err. It records every request it is sent. afterEvent, when set,
// is called after event i has been handed to the callback and the callback has
// returned, which lets a test look at what the consumer holds at that moment.
type scriptProvider struct {
	events     []provider.StreamEvent
	err        error
	afterEvent func(i int)
	reqs       []provider.Request
}

// Stream records req, sends the scripted events and returns the scripted error.
func (sp *scriptProvider) Stream(_ context.Context, req provider.Request, onEvent func(provider.StreamEvent)) error {
	sp.reqs = append(sp.reqs, req)
	for i, ev := range sp.events {
		onEvent(ev)
		if sp.afterEvent != nil {
			sp.afterEvent(i)
		}
	}
	return sp.err
}

// Event constructors for scripts.
func evThinkDelta() provider.StreamEvent {
	return provider.StreamEvent{Type: provider.EventThinkingDelta, Text: "hmm"}
}

func evThinkDone() provider.StreamEvent {
	return provider.StreamEvent{Type: provider.EventThinkingDone, Thinking: &provider.Thinking{Text: "hmm", Signature: "sig"}}
}

func evText(s string) provider.StreamEvent {
	return provider.StreamEvent{Type: provider.EventTextDelta, Text: s}
}

func evDone() provider.StreamEvent {
	return provider.StreamEvent{Type: provider.EventMessageDone, StopReason: provider.StopEndTurn}
}

func evErr(err error) provider.StreamEvent {
	return provider.StreamEvent{Type: provider.EventError, Err: err}
}

// eventTypes lists the agent event types of evs, in order.
func eventTypes(evs []agent.Event) []agent.EventType {
	out := make([]agent.EventType, len(evs))
	for i, e := range evs {
		out[i] = e.Type
	}
	return out
}

// thinkingBlocks counts the BlockThinking blocks in req's messages.
func thinkingBlocks(req provider.Request) int {
	n := 0
	for _, m := range req.Messages {
		for _, b := range m.Content {
			if b.Kind == provider.BlockThinking {
				n++
			}
		}
	}
	return n
}

// fallbackReq is an agent request whose history holds thinking blocks.
func fallbackReq() agent.Request {
	return agent.Request{
		System:    "sys",
		MaxTokens: 100,
		Messages: []agent.Message{
			{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "q1"}}},
			{Role: agent.RoleAssistant, Content: []agent.Block{
				{Kind: agent.BlockThinking, Thinking: &agent.Thinking{Text: "t", Signature: "s"}},
				{Kind: agent.BlockText, Text: "a1"},
			}},
			{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "q2"}}},
		},
	}
}

// fallbackFixture is a providerModel with a scripted main and a scripted
// fallback. Main asks for high thinking and no prompt caching; the fallback asks
// for prompt caching and a different model, so a request that took main's
// settings for the fallback differs from the right one.
type fallbackFixture struct {
	pm       *providerModel
	main, fb *scriptProvider
	hooks    []FallbackInfo
	got      []agent.Event
	log      []string // "hook" and "event" entries in arrival order
}

func newFallbackFixture(main, fb *scriptProvider) *fallbackFixture {
	f := &fallbackFixture{main: main, fb: fb}
	f.pm = &providerModel{
		p:             main,
		endpoint:      "main",
		model:         "main-model",
		thinking:      provider.ThinkingHigh,
		promptCaching: false,
		fallback:      &fallbackTarget{endpoint: "fb", p: fb, model: "fb-model", promptCaching: true},
		onFallback: func(i FallbackInfo) {
			f.hooks = append(f.hooks, i)
			f.log = append(f.log, "hook")
		},
	}
	return f
}

// run drives pm.Stream with req and records what reaches the callback.
func (f *fallbackFixture) run(ctx context.Context, req agent.Request) error {
	return f.pm.Stream(ctx, req, func(e agent.Event) {
		f.got = append(f.got, e)
		f.log = append(f.log, "event")
	})
}

// kindErr is a provider failure of the kind the anthropic client reports.
func kindErr(k anthropic.ErrorKind) error {
	return &anthropic.Error{Kind: k, Message: "boom"}
}

// TestProviderModelFallbackMainOK calls providerModel.Stream with a main that
// succeeds, after thinking. The fallback is never called and no hook fires; the
// events are the ones main sent, thinking first. The failing-main tests below are
// the positive control that a fallback behind this model does get called.
func TestProviderModelFallbackMainOK(t *testing.T) {
	main := &scriptProvider{events: []provider.StreamEvent{evThinkDelta(), evThinkDone(), evText("hi"), evDone()}}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
	f := newFallbackFixture(main, fb)

	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(fb.reqs) != 0 || len(f.hooks) != 0 {
		t.Errorf("fallback calls = %d, hooks = %d, want 0 and 0", len(fb.reqs), len(f.hooks))
	}
	want := []agent.EventType{agent.EventThinkingDelta, agent.EventThinkingDone, agent.EventTextDelta, agent.EventMessageDone}
	if !reflect.DeepEqual(eventTypes(f.got), want) {
		t.Errorf("events = %v, want %v", eventTypes(f.got), want)
	}
	if f.got[2].Text != "hi" {
		t.Errorf("text = %q, want main's %q", f.got[2].Text, "hi")
	}
}

// TestProviderModelFallbackBeforeAnyEvent calls providerModel.Stream with a main
// that fails with a rate-limit error before any event. The fallback answers.
// Checked: main's error is not forwarded; the hook fires once, with OK, before
// the fallback's first event; the fallback request has no thinking block, the
// fallback's model and caching, and thinking off; main's own request keeps its
// thinking blocks and settings (the control that the stripping is the fallback's
// alone); the caller's request is unmodified.
func TestProviderModelFallbackBeforeAnyEvent(t *testing.T) {
	mainErr := kindErr(anthropic.KindRateLimited)
	main := &scriptProvider{events: []provider.StreamEvent{evErr(mainErr)}, err: mainErr}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
	f := newFallbackFixture(main, fb)
	req := fallbackReq()
	before := fallbackReq()

	if err := f.run(context.Background(), req); err != nil {
		t.Fatalf("Stream: %v", err)
	}

	if want := []agent.EventType{agent.EventTextDelta, agent.EventMessageDone}; !reflect.DeepEqual(eventTypes(f.got), want) {
		t.Errorf("events = %v, want only the fallback's %v", eventTypes(f.got), want)
	}
	if want := []string{"hook", "event", "event"}; !reflect.DeepEqual(f.log, want) {
		t.Errorf("order = %v, want %v", f.log, want)
	}
	wantInfo := FallbackInfo{From: "main", To: "fb", Model: "fb-model", Reason: "rate_limited", OK: true}
	if len(f.hooks) != 1 || f.hooks[0] != wantInfo {
		t.Errorf("hooks = %+v, want exactly %+v", f.hooks, wantInfo)
	}

	if len(fb.reqs) != 1 {
		t.Fatalf("fallback requests = %d, want 1", len(fb.reqs))
	}
	fr := fb.reqs[0]
	if n := thinkingBlocks(fr); n != 0 {
		t.Errorf("fallback request has %d thinking blocks, want 0", n)
	}
	if fr.Model != "fb-model" {
		t.Errorf("fallback request model = %q, want fb-model", fr.Model)
	}
	if fr.Thinking != provider.ThinkingOff {
		t.Errorf("fallback request thinking = %v, want off", fr.Thinking)
	}
	if len(fr.System) != 1 || !fr.System[0].Cache {
		t.Errorf("fallback request system = %+v, want one block with the fallback's caching on", fr.System)
	}
	if len(fr.Messages) != 3 || fr.Messages[1].Content[0].Text != "a1" {
		t.Errorf("fallback request messages = %+v, want the history minus its thinking block", fr.Messages)
	}

	mr := main.reqs[0]
	if thinkingBlocks(mr) != 1 || mr.Model != "main-model" || mr.Thinking != provider.ThinkingHigh || mr.System[0].Cache {
		t.Errorf("main request = %+v, want its thinking block, model, high thinking and no caching", mr)
	}
	if !reflect.DeepEqual(req, before) {
		t.Errorf("caller's request changed: %+v, want %+v", req, before)
	}
}

// TestProviderModelFallbackNotAfterAText calls providerModel.Stream with a main
// that sends a text event and then fails. The fallback is not called, the
// hook does not fire, main's text and main's error event are forwarded, and
// Stream returns main's error.
func TestProviderModelFallbackNotAfterAText(t *testing.T) {
	mainErr := kindErr(anthropic.KindUnavailable)
	main := &scriptProvider{events: []provider.StreamEvent{evText("part"), evErr(mainErr)}, err: mainErr}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
	f := newFallbackFixture(main, fb)

	err := f.run(context.Background(), fallbackReq())
	if !errors.Is(err, mainErr) {
		t.Errorf("Stream error = %v, want main's", err)
	}
	if len(fb.reqs) != 0 || len(f.hooks) != 0 {
		t.Errorf("fallback calls = %d, hooks = %d, want 0 and 0", len(fb.reqs), len(f.hooks))
	}
	if want := []agent.EventType{agent.EventTextDelta, agent.EventError}; !reflect.DeepEqual(eventTypes(f.got), want) {
		t.Fatalf("events = %v, want %v", eventTypes(f.got), want)
	}
	if f.got[0].Text != "part" || !errors.Is(f.got[1].Err, mainErr) {
		t.Errorf("events = %+v, want main's text and main's error", f.got)
	}
}

// TestProviderModelFallbackDropsHeldThinking calls providerModel.Stream with a
// main that sends thinking and then fails. The thinking never reaches the
// callback and the fallback answers. TestProviderModelFallbackForwardsThinkingInOrder
// is the control: the same thinking events do reach the callback when main
// goes on to send text.
func TestProviderModelFallbackDropsHeldThinking(t *testing.T) {
	mainErr := kindErr(anthropic.KindStream)
	main := &scriptProvider{events: []provider.StreamEvent{evThinkDelta(), evThinkDone(), evErr(mainErr)}, err: mainErr}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
	f := newFallbackFixture(main, fb)

	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if want := []agent.EventType{agent.EventTextDelta, agent.EventMessageDone}; !reflect.DeepEqual(eventTypes(f.got), want) {
		t.Errorf("events = %v, want only the fallback's %v", eventTypes(f.got), want)
	}
	if len(f.hooks) != 1 || f.hooks[0].Reason != "stream" {
		t.Errorf("hooks = %+v, want one with reason stream", f.hooks)
	}
}

// TestProviderModelFallbackForwardsThinkingInOrder calls providerModel.Stream
// with a main that sends thinking, then text, then MessageDone. The held
// thinking reaches the callback before the text, in the order sent.
func TestProviderModelFallbackForwardsThinkingInOrder(t *testing.T) {
	main := &scriptProvider{events: []provider.StreamEvent{evThinkDelta(), evThinkDone(), evText("hi"), evDone()}}
	f := newFallbackFixture(main, &scriptProvider{})

	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	want := []agent.EventType{agent.EventThinkingDelta, agent.EventThinkingDone, agent.EventTextDelta, agent.EventMessageDone}
	if !reflect.DeepEqual(eventTypes(f.got), want) {
		t.Fatalf("events = %v, want %v", eventTypes(f.got), want)
	}
	if f.got[1].Thinking == nil || f.got[1].Thinking.Signature != "sig" {
		t.Errorf("thinking payload = %+v, want the signature sent", f.got[1].Thinking)
	}
}

// TestProviderModelNoFallbackForwardsThinkingLive calls providerModel.Stream
// with no fallback configured. Right after main's first thinking event has been
// handed over, and before main's next event is sent, the callback already holds
// it: nothing is buffered. The same script behind a model that has a fallback is
// the control that the probe sees a buffer: there the callback holds nothing at
// that point.
func TestProviderModelNoFallbackForwardsThinkingLive(t *testing.T) {
	run := func(withFallback bool) (heldAfterFirst int) {
		var got []agent.Event
		main := &scriptProvider{events: []provider.StreamEvent{evThinkDelta(), evText("hi"), evDone()}}
		main.afterEvent = func(i int) {
			if i == 0 {
				heldAfterFirst = len(got)
			}
		}
		pm := &providerModel{p: main, model: "m"}
		if withFallback {
			pm.fallback = &fallbackTarget{endpoint: "fb", p: &scriptProvider{}, model: "f"}
		}
		if err := pm.Stream(context.Background(), fallbackReq(), func(e agent.Event) { got = append(got, e) }); err != nil {
			t.Fatalf("Stream: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("withFallback=%v: %d events, want 3", withFallback, len(got))
		}
		return heldAfterFirst
	}

	if n := run(true); n != 0 {
		t.Fatalf("control: with a fallback the callback held %d events after the first thinking event, want 0", n)
	}
	if n := run(false); n != 1 {
		t.Errorf("with no fallback the callback held %d events after the first thinking event, want 1 (live)", n)
	}
}

// TestProviderModelFallbackNotOnSilentSuccess calls providerModel.Stream with a
// main that sends only thinking and returns nil: that is no failure, so the
// fallback is not called, and the held thinking is passed on as it would be with
// no fallback. The thinking-only failure in TestProviderModelFallbackDropsHeldThinking
// is the control that the fallback is otherwise ready.
func TestProviderModelFallbackNotOnSilentSuccess(t *testing.T) {
	main := &scriptProvider{events: []provider.StreamEvent{evThinkDelta(), evThinkDone()}}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
	f := newFallbackFixture(main, fb)

	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(fb.reqs) != 0 || len(f.hooks) != 0 {
		t.Errorf("fallback calls = %d, hooks = %d, want 0 and 0", len(fb.reqs), len(f.hooks))
	}
	if want := []agent.EventType{agent.EventThinkingDelta, agent.EventThinkingDone}; !reflect.DeepEqual(eventTypes(f.got), want) {
		t.Errorf("events = %v, want main's thinking %v", eventTypes(f.got), want)
	}
}

// TestProviderModelFallbackNotOnCancellation calls providerModel.Stream with a
// main that fails after thinking and the fallback ready. When the request is
// cancelled (ctx done, or an error that is context.Canceled or
// context.DeadlineExceeded) the fallback is not called, the hook does not fire,
// and the held thinking and the error event are forwarded as they would be with
// no fallback. A plain error on a live ctx is the control: it does fall back.
func TestProviderModelFallbackNotOnCancellation(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name         string
		ctx          context.Context
		err          error
		wantFallback bool
	}{
		{"control: plain error, live ctx", context.Background(), errors.New("boom"), true},
		{"ctx done, plain error", cancelled, errors.New("boom"), false},
		{"context.Canceled, live ctx", context.Background(), fmt.Errorf("wrapped: %w", context.Canceled), false},
		{"context.DeadlineExceeded, live ctx", context.Background(), fmt.Errorf("wrapped: %w", context.DeadlineExceeded), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			main := &scriptProvider{events: []provider.StreamEvent{evThinkDelta(), evErr(tc.err)}, err: tc.err}
			fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
			f := newFallbackFixture(main, fb)

			err := f.run(tc.ctx, fallbackReq())
			if tc.wantFallback {
				if err != nil || len(fb.reqs) != 1 || len(f.hooks) != 1 {
					t.Errorf("err = %v, fallback calls = %d, hooks = %d, want nil, 1, 1", err, len(fb.reqs), len(f.hooks))
				}
				return
			}
			if !errors.Is(err, tc.err) {
				t.Errorf("Stream error = %v, want main's %v", err, tc.err)
			}
			if len(fb.reqs) != 0 || len(f.hooks) != 0 {
				t.Errorf("fallback calls = %d, hooks = %d, want 0 and 0", len(fb.reqs), len(f.hooks))
			}
			if want := []agent.EventType{agent.EventThinkingDelta, agent.EventError}; !reflect.DeepEqual(eventTypes(f.got), want) {
				t.Errorf("events = %v, want %v", eventTypes(f.got), want)
			}
		})
	}
}

// TestProviderModelFallbackAlsoFails calls providerModel.Stream with a main that
// fails before any event and a fallback that fails too. The hook fires once; its
// OK is false when the fallback passed nothing or only an error, true when it had
// already passed text. The fallback's error is the one forwarded and returned,
// never main's. The last case is the control for OK: it is true there.
func TestProviderModelFallbackAlsoFails(t *testing.T) {
	mainErr := kindErr(anthropic.KindUnavailable)
	fbErr := kindErr(anthropic.KindAuth)

	tests := []struct {
		name       string
		fbEvents   []provider.StreamEvent
		wantOK     bool
		wantEvents []agent.EventType
	}{
		{"error event first", []provider.StreamEvent{evErr(fbErr)}, false, []agent.EventType{agent.EventError}},
		{"error returned, no event", nil, false, []agent.EventType{}},
		{"error after text", []provider.StreamEvent{evText("x"), evErr(fbErr)}, true, []agent.EventType{agent.EventTextDelta, agent.EventError}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			main := &scriptProvider{events: []provider.StreamEvent{evErr(mainErr)}, err: mainErr}
			fb := &scriptProvider{events: tc.fbEvents, err: fbErr}
			f := newFallbackFixture(main, fb)

			err := f.run(context.Background(), fallbackReq())
			if !errors.Is(err, fbErr) || errors.Is(err, mainErr) {
				t.Errorf("Stream error = %v, want the fallback's", err)
			}
			if len(f.hooks) != 1 || f.hooks[0].OK != tc.wantOK {
				t.Errorf("hooks = %+v, want one with OK=%v", f.hooks, tc.wantOK)
			}
			if !reflect.DeepEqual(eventTypes(f.got), tc.wantEvents) {
				t.Errorf("events = %v, want %v", eventTypes(f.got), tc.wantEvents)
			}
			for _, e := range f.got {
				if e.Type == agent.EventError && !errors.Is(e.Err, fbErr) {
					t.Errorf("forwarded error = %v, want the fallback's", e.Err)
				}
			}
		})
	}
}

// TestProviderModelFallbackReasonWithoutKind calls providerModel.Stream with a
// main that fails with an error that is not an *anthropic.Error: the hook's
// Reason is "error". The wrapped *anthropic.Error case is the control that a
// Kind is read through errors.As.
func TestProviderModelFallbackReasonWithoutKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"plain error", errors.New("boom"), "error"},
		{"wrapped *anthropic.Error", fmt.Errorf("wrapped: %w", kindErr(anthropic.KindBilling)), "billing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := &scriptProvider{err: tc.err}
			fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
			f := newFallbackFixture(main, fb)
			if err := f.run(context.Background(), fallbackReq()); err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if len(f.hooks) != 1 || f.hooks[0].Reason != tc.want {
				t.Errorf("hooks = %+v, want one with reason %q", f.hooks, tc.want)
			}
		})
	}
}

// TestWithoutThinkingDropsBlocksAndEmptiedMessages calls withoutThinking
// directly. Thinking blocks go, including one with a nil payload; a message left
// with no block is dropped; the input is unchanged.
func TestWithoutThinkingDropsBlocksAndEmptiedMessages(t *testing.T) {
	in := []agent.Message{
		{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "q"}}},
		{Role: agent.RoleAssistant, Content: []agent.Block{
			{Kind: agent.BlockThinking, Thinking: &agent.Thinking{Text: "t"}},
			{Kind: agent.BlockThinking},
		}},
		{Role: agent.RoleAssistant, Content: []agent.Block{
			{Kind: agent.BlockThinking, Thinking: &agent.Thinking{Text: "t"}},
			{Kind: agent.BlockText, Text: "a"},
		}},
	}
	snapshot := []agent.Message{
		{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "q"}}},
		{Role: agent.RoleAssistant, Content: []agent.Block{
			{Kind: agent.BlockThinking, Thinking: &agent.Thinking{Text: "t"}},
			{Kind: agent.BlockThinking},
		}},
		{Role: agent.RoleAssistant, Content: []agent.Block{
			{Kind: agent.BlockThinking, Thinking: &agent.Thinking{Text: "t"}},
			{Kind: agent.BlockText, Text: "a"},
		}},
	}

	out := withoutThinking(in)
	if len(out) != 2 || out[0].Content[0].Text != "q" || len(out[1].Content) != 1 || out[1].Content[0].Text != "a" {
		t.Errorf("out = %+v, want the user message and the assistant message's text only", out)
	}
	if !reflect.DeepEqual(in, snapshot) {
		t.Errorf("input changed: %+v", in)
	}
}

// fallbackApp is an App whose endpoints are the ones newFallbackApp defines, with
// a fallback list over them and a builder that returns one scripted provider per
// endpoint name. built records the endpoint names the builder was asked for.
type fallbackApp struct {
	a     *App
	prov  map[string]*scriptProvider
	built []string
	logp  string
}

const (
	keyMain  = "KEY-MAIN-SECRET"
	keyGood  = "KEY-GOOD-SECRET"
	keyGood2 = "KEY-GOOD2-SECRET"
)

func newFallbackApp(t *testing.T, fallback []string) *fallbackApp {
	t.Helper()
	cfg := config.Defaults()
	cfg.Provider.Default = "main"
	cfg.Provider.Endpoints = map[string]config.EndpointConfig{
		"main":    {APIKeyEnv: "MAIN_KEY", Model: "main-model", Thinking: "high"},
		"nokey":   {APIKeyEnv: "NOKEY_KEY", Model: "nokey-model"},
		"nobuild": {APIKeyEnv: "NOBUILD_KEY", Model: "nobuild-model"},
		"good":    {APIKeyEnv: "GOOD_KEY", Model: "good-model", PromptCaching: true, Thinking: "high"},
		"good2":   {APIKeyEnv: "GOOD2_KEY", Model: "good2-model"},
	}
	cfg.Models.Fallback = fallback
	cfg.Session.StorageDir = filepath.Join(t.TempDir(), "sessions")

	fa := &fallbackApp{prov: map[string]*scriptProvider{}}
	fa.logp = filepath.Join(t.TempDir(), "debug.log")
	log, err := telemetry.New(telemetry.Options{Path: fa.logp, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	fa.a = testAppWithConfig(t, cfg, newCollector(-1))
	fa.a.log = log
	fa.a.providerBuilder = func(endpoint string, _ config.EndpointConfig, _, _, _ string, _ *telemetry.Logger) (provider.Provider, error) {
		fa.built = append(fa.built, endpoint)
		if endpoint == "nobuild" {
			return nil, errors.New("cannot build")
		}
		sp := &scriptProvider{}
		fa.prov[endpoint] = sp
		return sp, nil
	}
	t.Cleanup(func() {
		fa.a.Close()
	})
	return fa
}

// fallbackGetenv resolves a key for every endpoint newFallbackApp defines except nokey.
func fallbackGetenv(name string) string {
	switch name {
	case "MAIN_KEY":
		return keyMain
	case "GOOD_KEY":
		return keyGood
	case "GOOD2_KEY":
		return keyGood2
	case "NOBUILD_KEY":
		return "KEY-NOBUILD-SECRET"
	}
	return ""
}

// TestGetActiveModelBuildsFirstUsableFallback calls App.GetActiveModel with the
// fallback list nokey, nobuild, good, good2. The entry with no key and the entry
// that does not build are skipped, with a debug line naming each and no key; good
// is used, and good2 is never built. The model it returns then fails on main and
// answers from good, with thinking off whatever good's own setting is, good's model
// and caching, and the caller's request unchanged. The model carries the App's
// hook. A list with no usable entry
// gives a model with no fallback.
func TestGetActiveModelBuildsFirstUsableFallback(t *testing.T) {
	fa := newFallbackApp(t, []string{"nokey", "nobuild", "good", "good2"})
	m := fa.a.GetActiveModel(fallbackGetenv)
	pm, ok := m.(*providerModel)
	if !ok || pm == nil {
		t.Fatalf("GetActiveModel = %T, want *providerModel", m)
	}
	if pm.endpoint != "main" {
		t.Errorf("endpoint = %q, want main", pm.endpoint)
	}
	if pm.fallback == nil || pm.fallback.endpoint != "good" || pm.fallback.model != "good-model" || !pm.fallback.promptCaching {
		t.Fatalf("fallback = %+v, want endpoint good, model good-model, caching on", pm.fallback)
	}
	if pm.onFallback == nil {
		t.Errorf("onFallback is nil, want the App's hook")
	}
	if want := []string{"main", "nobuild", "good"}; !reflect.DeepEqual(fa.built, want) {
		t.Errorf("builder asked for %v, want %v (nokey has no key, good2 comes after good)", fa.built, want)
	}

	mainErr := kindErr(anthropic.KindUnavailable)
	fa.prov["main"].events = []provider.StreamEvent{evErr(mainErr)}
	fa.prov["main"].err = mainErr
	fa.prov["good"].events = []provider.StreamEvent{evText("fb"), evDone()}
	req := fallbackReq()
	before := fallbackReq()
	var got []agent.Event
	if err := m.Stream(context.Background(), req, func(e agent.Event) { got = append(got, e) }); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if want := []agent.EventType{agent.EventTextDelta, agent.EventMessageDone}; !reflect.DeepEqual(eventTypes(got), want) {
		t.Errorf("events = %v, want the fallback's %v", eventTypes(got), want)
	}
	if len(fa.prov["good"].reqs) != 1 {
		t.Fatalf("good was sent %d requests, want 1", len(fa.prov["good"].reqs))
	}
	fr := fa.prov["good"].reqs[0]
	if fr.Thinking != provider.ThinkingOff || fr.Model != "good-model" || thinkingBlocks(fr) != 0 || !fr.System[0].Cache {
		t.Errorf("fallback request = %+v, want thinking off, good-model, no thinking block, caching on", fr)
	}
	if mr := fa.prov["main"].reqs[0]; mr.Thinking != provider.ThinkingHigh || thinkingBlocks(mr) != 1 {
		t.Errorf("main request = %+v, want high thinking and its thinking block", mr)
	}
	if !reflect.DeepEqual(req, before) {
		t.Errorf("caller's request changed: %+v, want %+v", req, before)
	}

	raw, err := os.ReadFile(fa.logp)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(raw)
	for _, want := range []string{`"endpoint":"nokey"`, `"reason":"no API key"`, `"endpoint":"nobuild"`, `"reason":"provider did not build"`} {
		if !strings.Contains(logText, want) {
			t.Errorf("debug log lacks %s:\n%s", want, logText)
		}
	}
	for _, secret := range []string{keyMain, keyGood, keyGood2, "KEY-NOBUILD-SECRET"} {
		if strings.Contains(logText, secret) {
			t.Errorf("debug log holds the key %q", secret)
		}
	}

	none := newFallbackApp(t, []string{"nokey", "nobuild"})
	nm, ok := none.a.GetActiveModel(fallbackGetenv).(*providerModel)
	if !ok || nm == nil {
		t.Fatalf("GetActiveModel with no usable fallback returned %T", nm)
	}
	if nm.fallback != nil {
		t.Errorf("fallback = %+v with no usable entry, want nil", nm.fallback)
	}
}

// TestGetActiveModelFallbackSkipsMainEndpoint calls App.GetActiveModel with a
// fallback list that names the main endpoint first. That entry is skipped, with a
// debug line naming it, and the next entry is the fallback. Its provider is never
// built: the builder is asked for main once, for the main model itself.
func TestGetActiveModelFallbackSkipsMainEndpoint(t *testing.T) {
	fa := newFallbackApp(t, []string{"main", "good"})
	pm, ok := fa.a.GetActiveModel(fallbackGetenv).(*providerModel)
	if !ok || pm == nil {
		t.Fatalf("GetActiveModel returned %T", pm)
	}
	if pm.fallback == nil || pm.fallback.endpoint != "good" {
		t.Fatalf("fallback = %+v, want endpoint good", pm.fallback)
	}
	if want := []string{"main", "good"}; !reflect.DeepEqual(fa.built, want) {
		t.Errorf("builder asked for %v, want %v", fa.built, want)
	}
	raw, err := os.ReadFile(fa.logp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"endpoint":"main"`) || !strings.Contains(string(raw), `"reason":"is the main endpoint"`) {
		t.Errorf("debug log does not name main as skipped:\n%s", raw)
	}
}

// fbCatalogTOML holds per-token rows with different rates and output
// limits, so a request or a cost that took the wrong model's row differs from
// the right one. main-model: 100 in, 200 out, 10 read, 20 write per MTok, 8192
// max output. fb-model: 7, 9, 1, 3, 2000 max output.
const fbCatalogTOML = "[[model]]\nid = \"main-model\"\ncontext_window = 200000\nmax_output = 8192\n" +
	"pricing = \"per_token\"\ninput_per_mtok = 100\noutput_per_mtok = 200\ncache_read_per_mtok = 10\ncache_write_per_mtok = 20\n" +
	"[[model]]\nid = \"fb-model\"\ncontext_window = 200000\nmax_output = 2000\n" +
	"pricing = \"per_token\"\ninput_per_mtok = 7\noutput_per_mtok = 9\ncache_read_per_mtok = 1\ncache_write_per_mtok = 3\n"

// TestProviderModelFallbackClampsMaxTokens calls providerModel.Stream with a main
// that fails before any event. The fallback request's MaxTokens is the caller's
// when that is below the fallback model's catalog MaxOutput and the MaxOutput
// when it is above; main's own request keeps the caller's figure in every case
// (the control that the cut is the fallback's alone). The last case has no
// catalog on the adapter, so the embedded one answers.
func TestProviderModelFallbackClampsMaxTokens(t *testing.T) {
	embeddedMax := model.Embedded().Lookup(sonnetID).MaxOutput
	tests := []struct {
		name      string
		catalog   *model.Catalog
		fbModel   string
		maxTokens int
		want      int
	}{
		{"above the fallback's limit", userCatalog(t, fbCatalogTOML), "fb-model", 8000, 2000},
		{"below the fallback's limit", userCatalog(t, fbCatalogTOML), "fb-model", 1500, 1500},
		{"embedded catalog when nil", nil, sonnetID, embeddedMax + 5000, embeddedMax},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mainErr := kindErr(anthropic.KindUnavailable)
			main := &scriptProvider{events: []provider.StreamEvent{evErr(mainErr)}, err: mainErr}
			fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
			f := newFallbackFixture(main, fb)
			f.pm.catalog = tc.catalog
			f.pm.fallback.model = tc.fbModel
			req := fallbackReq()
			req.MaxTokens = tc.maxTokens

			if err := f.run(context.Background(), req); err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if got := fb.reqs[0].MaxTokens; got != tc.want {
				t.Errorf("fallback request MaxTokens = %d, want %d", got, tc.want)
			}
			if got := main.reqs[0].MaxTokens; got != tc.maxTokens {
				t.Errorf("main request MaxTokens = %d, want the caller's %d", got, tc.maxTokens)
			}
			if req.MaxTokens != tc.maxTokens {
				t.Errorf("caller's request MaxTokens changed to %d", req.MaxTokens)
			}
		})
	}
}

// TestProviderModelFallbackLateEventAfterHeldError calls providerModel.Stream
// with a main that sends an error event and then another event before returning
// its error. The later event ends the hold: the error and the later event are
// forwarded in the order sent, the fallback is not called, no hook fires, and
// Stream returns main's error. The subtests vary the later event; the text
// case is the control, since a text event releases the hold with or without the
// guards the thinking and error cases depend on.
func TestProviderModelFallbackLateEventAfterHeldError(t *testing.T) {
	mainErr := kindErr(anthropic.KindStream)
	lateErr := kindErr(anthropic.KindUnavailable)
	tests := []struct {
		name string
		late provider.StreamEvent
		want []agent.EventType
	}{
		{"control: late text", evText("late"), []agent.EventType{agent.EventError, agent.EventTextDelta}},
		{"late thinking", evThinkDelta(), []agent.EventType{agent.EventError, agent.EventThinkingDelta}},
		{"late error", evErr(lateErr), []agent.EventType{agent.EventError, agent.EventError}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			main := &scriptProvider{events: []provider.StreamEvent{evErr(mainErr), tc.late}, err: mainErr}
			fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
			f := newFallbackFixture(main, fb)

			err := f.run(context.Background(), fallbackReq())
			if !errors.Is(err, mainErr) {
				t.Errorf("Stream error = %v, want main's", err)
			}
			if len(fb.reqs) != 0 || len(f.hooks) != 0 {
				t.Errorf("fallback calls = %d, hooks = %d, want 0 and 0", len(fb.reqs), len(f.hooks))
			}
			if !reflect.DeepEqual(eventTypes(f.got), tc.want) {
				t.Fatalf("events = %v, want %v", eventTypes(f.got), tc.want)
			}
			if !errors.Is(f.got[0].Err, mainErr) {
				t.Errorf("first forwarded error = %v, want main's", f.got[0].Err)
			}
		})
	}
}

// TestWithoutThinkingLeavesAdjacentSameRoleMessagesUnmerged calls
// withoutThinking with a history whose assistant message holds only thinking: it
// is dropped, and the two user messages around it end up adjacent and are not
// merged into one.
func TestWithoutThinkingLeavesAdjacentSameRoleMessagesUnmerged(t *testing.T) {
	in := []agent.Message{
		{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "q1"}}},
		{Role: agent.RoleAssistant, Content: []agent.Block{{Kind: agent.BlockThinking, Thinking: &agent.Thinking{Text: "t"}}}},
		{Role: agent.RoleUser, Content: []agent.Block{{Kind: agent.BlockText, Text: "q2"}}},
	}
	out := withoutThinking(in)
	if len(out) != 2 || out[0].Role != agent.RoleUser || out[1].Role != agent.RoleUser {
		t.Fatalf("out = %+v, want two user messages", out)
	}
	if len(out[0].Content) != 1 || out[0].Content[0].Text != "q1" || len(out[1].Content) != 1 || out[1].Content[0].Text != "q2" {
		t.Errorf("out = %+v, want q1 and q2 in separate messages", out)
	}
}

// TestProviderModelFallbackPassesNothingAndSucceeds calls providerModel.Stream
// with a main that fails before any event and a fallback that sends no event and
// returns nil. The hook fires once with OK=false: nothing answered. The
// fallback-answers test is the control that OK is true when an event arrives.
func TestProviderModelFallbackPassesNothingAndSucceeds(t *testing.T) {
	mainErr := kindErr(anthropic.KindUnavailable)
	main := &scriptProvider{events: []provider.StreamEvent{evErr(mainErr)}, err: mainErr}
	fb := &scriptProvider{}
	f := newFallbackFixture(main, fb)

	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(fb.reqs) != 1 {
		t.Fatalf("fallback calls = %d, want 1", len(fb.reqs))
	}
	if len(f.hooks) != 1 || f.hooks[0].OK {
		t.Errorf("hooks = %+v, want one with OK=false", f.hooks)
	}
	if len(f.got) != 0 {
		t.Errorf("events = %v, want none", eventTypes(f.got))
	}
}

// TestProviderModelAnsweredModel calls providerModel.AnsweredModel around
// Stream calls: before any call it is the configured model; after a call the
// fallback answered it is the fallback's model; after a later call main
// answered it is the configured model again.
func TestProviderModelAnsweredModel(t *testing.T) {
	mainErr := kindErr(anthropic.KindUnavailable)
	failing := &scriptProvider{events: []provider.StreamEvent{evErr(mainErr)}, err: mainErr}
	healthy := &scriptProvider{events: []provider.StreamEvent{evText("hi"), evDone()}}
	fb := &scriptProvider{events: []provider.StreamEvent{evText("fb"), evDone()}}
	f := newFallbackFixture(failing, fb)

	if got := f.pm.AnsweredModel(); got != "main-model" {
		t.Errorf("before any call = %q, want main-model", got)
	}
	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if got := f.pm.AnsweredModel(); got != "fb-model" {
		t.Errorf("after a fallback call = %q, want fb-model", got)
	}
	f.pm.p = healthy
	if err := f.run(context.Background(), fallbackReq()); err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if got := f.pm.AnsweredModel(); got != "main-model" {
		t.Errorf("after a call main answered = %q, want main-model", got)
	}
}
