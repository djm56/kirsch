// Package app wires the pieces together and routes between them.
//
// provider_model.go adapts a provider.Provider to the agent.Model interface so
// that the agent turn machinery can drive a real HTTP endpoint. It is wiring,
// not business logic: it only translates between the two type systems.
package app

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/provider/anthropic"
	"github.com/djm56/kirsch/internal/provider/openaichat"
)

// providerModel adapts provider.Provider to agent.Model.
type providerModel struct {
	p provider.Provider
	// endpoint is the name of the endpoint p talks to. It fills
	// FallbackInfo.From.
	endpoint string
	// api is the wire format of the endpoint (provider.APIAnthropicMessages or
	// provider.APIOpenAIChat). It labels the thinking the endpoint makes (see
	// thinkingOrigin) and, on a Messages endpoint, makes Stream leave out
	// thinking from any other api (see withoutForeignThinking). Empty is
	// provider.APIAnthropicMessages, as in EndpointConfig.APIName, so a
	// hand-built value takes the same path as one from newProviderModel.
	api string
	// catalog resolves Info. Nil means the embedded catalog.
	catalog       *model.Catalog
	model         string
	promptCaching bool
	thinking      provider.ThinkingLevel
	// fallback is the endpoint a request is re-sent to when p fails. Nil means
	// there is none, and Stream then forwards p's events as they arrive.
	fallback *fallbackTarget
	// onFallback is called once per fallback attempt; see FallbackInfo. Nil is
	// allowed.
	onFallback func(FallbackInfo)

	// answeredMu guards answered.
	answeredMu sync.Mutex
	// answered is the model id that answered the latest Stream call: model, or
	// the fallback's model once that call went to the fallback. Empty before the
	// first call.
	answered string
	// answeredEndpoint is the endpoint that answered the latest Stream call:
	// endpoint, or the fallback's once that call went to the fallback. Empty before
	// the first call. It is set together with answered.
	answeredEndpoint string
}

// fallbackTarget is the one endpoint a failed request is re-sent to.
type fallbackTarget struct {
	endpoint string
	p        provider.Provider
	// api is the fallback endpoint's wire format, as for providerModel.api. It
	// labels the thinking a reply from the fallback carries.
	api           string
	model         string
	promptCaching bool
}

// FallbackInfo describes one attempt to answer a request from the fallback
// endpoint after the main endpoint failed.
type FallbackInfo struct {
	From   string // the main endpoint's name
	To     string // the fallback endpoint's name
	Model  string // the fallback endpoint's model id
	Reason string // the Kind (anthropic.ErrorKind or openaichat.ErrorKind) of main's failure, or "error" when it carried none
	OK     bool   // true when the fallback's first event was not an error; false when it was an error, or the fallback passed no event
}

// cat returns the catalog the adapter was built with, or the embedded one when
// that is nil.
func (pm *providerModel) cat() *model.Catalog {
	if pm.catalog == nil {
		return model.Embedded()
	}
	return pm.catalog
}

// Info returns capability information for the configured model, read from the
// catalog the adapter was built with, or the embedded one when that is nil.
func (pm *providerModel) Info() agent.ModelInfo {
	info := pm.cat().Lookup(pm.model)
	return agent.ModelInfo{
		ContextWindow: info.ContextWindow,
		MaxOutput:     info.MaxOutput,
	}
}

// setAnswered records id as the model, and endpoint as the endpoint, answering the
// current Stream call.
func (pm *providerModel) setAnswered(id, endpoint string) {
	pm.answeredMu.Lock()
	pm.answered = id
	pm.answeredEndpoint = endpoint
	pm.answeredMu.Unlock()
}

// AnsweredEndpoint returns the name of the endpoint that answered the latest
// Stream call: this adapter's endpoint, or the fallback's when that call was sent
// to the fallback. The quota ledger counts the call against it. Before any call it
// returns the adapter's own endpoint, which is empty for a hand-built adapter.
func (pm *providerModel) AnsweredEndpoint() string {
	pm.answeredMu.Lock()
	defer pm.answeredMu.Unlock()
	if pm.answeredEndpoint == "" {
		return pm.endpoint
	}
	return pm.answeredEndpoint
}

// AnsweredModel returns the model id that answered the latest Stream call: the
// configured model, or the fallback's model when that call was sent to the
// fallback. Usage the call reported is priced at this model's rates. Before any
// call it returns the configured model.
func (pm *providerModel) AnsweredModel() string {
	pm.answeredMu.Lock()
	defer pm.answeredMu.Unlock()
	if pm.answered == "" {
		return pm.model
	}
	return pm.answered
}

// providerCompat copies a catalog row's compat flags onto the neutral type, which
// internal/provider declares because it does not import internal/model.
func providerCompat(c model.Compat) provider.Compat {
	return provider.Compat{
		BetweenTools:    c.BetweenTools,
		NoParallelTools: c.NoParallelTools,
		StrictTools:     c.StrictTools,
		MaxTokensField:  c.MaxTokensField,
	}
}

// compatFor returns the compat flags of the catalog row for modelID, from the
// catalog the adapter was built with (the embedded one when that is nil). A
// model the catalog does not know has no row, and gets the zero Compat.
func (pm *providerModel) compatFor(modelID string) model.Compat {
	return pm.cat().Lookup(modelID).Compat
}

// buildRequest translates an agent.Request into a provider.Request for the
// given model, its compat flags, prompt-caching setting and thinking level.
func buildRequest(req agent.Request, modelID string, compat model.Compat, promptCaching bool, thinking provider.ThinkingLevel) provider.Request {
	preq := provider.Request{
		Model:     modelID,
		MaxTokens: req.MaxTokens,
		Thinking:  thinking,
		Compat:    providerCompat(compat),
	}

	// The static block comes first and the dynamic block second, each marked for
	// caching when prompt caching is on, so a cache prefix up to the first block
	// is the same in every repository. An empty block is never sent.
	if req.System != "" {
		preq.System = append(preq.System, provider.SystemBlock{Text: req.System, Cache: promptCaching})
	}
	if req.SystemDynamic != "" {
		preq.System = append(preq.System, provider.SystemBlock{Text: req.SystemDynamic, Cache: promptCaching})
	}

	if len(req.Tools) > 0 {
		preq.Tools = make([]provider.ToolDef, len(req.Tools))
		for i, t := range req.Tools {
			preq.Tools[i] = provider.ToolDef{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: t.InputSchema,
			}
		}
	}

	if len(req.Messages) > 0 {
		preq.Messages = make([]provider.Message, len(req.Messages))
		for i, m := range req.Messages {
			preq.Messages[i] = provider.Message{
				Role:    provider.Role(m.Role),
				Content: agentBlocksToProvider(m.Content),
			}
		}
	}

	return preq
}

// forwardEvents returns a provider callback that maps each event to its agent
// event, labelled with origin (see thinkingOrigin), and passes it to onEvent.
func forwardEvents(origin string, onEvent func(agent.Event)) func(provider.StreamEvent) {
	return func(ev provider.StreamEvent) {
		// An event with no agent counterpart, such as a retry event, is dropped
		// here. providerModel holds no logger; the Client that sends a retry event
		// writes its own "provider retry" debug line.
		if ae, ok := providerEventToAgent(ev, origin); ok {
			onEvent(ae)
		}
	}
}

// Stream translates an agent.Request into a provider.Request, forwards events
// to the provider, and maps each provider.StreamEvent back into an agent.Event.
//
// With no fallback, events are forwarded as they arrive. With one, see
// streamWithFallback. Each call starts with AnsweredModel back at the configured
// model.
func (pm *providerModel) Stream(ctx context.Context, req agent.Request, onEvent func(agent.Event)) error {
	pm.setAnswered(pm.model, pm.endpoint)
	// Filter a copy: req.Messages is the stored conversation and stays as it is.
	// streamFallback is given the unfiltered req, and drops all thinking itself.
	sendReq := req
	if pm.api == "" || pm.api == provider.APIAnthropicMessages {
		sendReq.Messages = withoutForeignThinking(req.Messages)
	}
	preq := buildRequest(sendReq, pm.model, pm.compatFor(pm.model), pm.promptCaching, pm.thinking)
	if pm.fallback == nil {
		return pm.p.Stream(ctx, preq, forwardEvents(thinkingOrigin(pm.api), onEvent))
	}
	return pm.streamWithFallback(ctx, req, preq, onEvent)
}

// streamWithFallback sends preq to the main endpoint and, when that endpoint
// fails before anything but thinking has been passed on, re-sends req once to
// the fallback endpoint.
//
// Main's thinking events are held back, and so is a terminal EventError, until
// main's first event of another type; at that point the held events are passed on
// in order and every later event is forwarded live. Once that has happened main's
// outcome stands, failure included. If main fails before it, the held events are
// dropped, except that a cancelled request (ctx done, or an error that is
// context.Canceled or context.DeadlineExceeded) takes no fallback and gets the
// held events and the error as an unbuffered run would have. A failure is a
// terminal EventError or a non-nil return from Stream.
//
// A later event arriving after a held EventError releases the held events and the
// error first, so such a stream is forwarded as it is without a fallback.
func (pm *providerModel) streamWithFallback(ctx context.Context, req agent.Request, preq provider.Request, onEvent func(agent.Event)) error {
	var (
		held   []agent.Event // main's thinking events, in arrival order
		failEv *agent.Event  // main's EventError, not yet passed on
		live   bool          // true once main's events are passed on as they arrive
	)
	release := func() {
		for _, h := range held {
			onEvent(h)
		}
		held = nil
		if failEv != nil {
			onEvent(*failEv)
			failEv = nil
		}
		live = true
	}

	origin := thinkingOrigin(pm.api)
	mainErr := pm.p.Stream(ctx, preq, func(ev provider.StreamEvent) {
		ae, ok := providerEventToAgent(ev, origin)
		if !ok {
			return
		}
		if live {
			onEvent(ae)
			return
		}
		switch {
		case failEv == nil && (ae.Type == agent.EventThinkingDelta || ae.Type == agent.EventThinkingDone):
			held = append(held, ae)
		case failEv == nil && ae.Type == agent.EventError:
			failEv = &ae
		default:
			release()
			onEvent(ae)
		}
	})
	if live {
		return mainErr
	}

	var evErr error
	if failEv != nil {
		evErr = failEv.Err
	}
	if (failEv == nil && mainErr == nil) || wasCancelled(ctx, evErr, mainErr) {
		release()
		return mainErr
	}
	return pm.streamFallback(ctx, req, failureReason(evErr, mainErr), onEvent)
}

// wasCancelled reports whether the request was cancelled: ctx is done, or one of
// errs is context.Canceled or context.DeadlineExceeded.
func wasCancelled(ctx context.Context, errs ...error) bool {
	if ctx.Err() != nil {
		return true
	}
	for _, err := range errs {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return true
		}
	}
	return false
}

// failureReason labels main's failure for FallbackInfo.Reason: the Kind of the
// first *anthropic.Error or *openaichat.Error found in errs, or "error" when
// none carries one.
//
// It uses two errors.As calls rather than an interface: both error types expose
// Kind as a field, so neither can also have a Kind() method, and adding a
// differently named method to both adapters would widen this step for no gain.
func failureReason(errs ...error) string {
	for _, err := range errs {
		var ae *anthropic.Error
		if errors.As(err, &ae) {
			return string(ae.Kind)
		}
		var oe *openaichat.Error
		if errors.As(err, &oe) {
			return string(oe.Kind)
		}
	}
	return "error"
}

// streamFallback re-sends req to the fallback endpoint and forwards its events
// live. The request carries no thinking block, the fallback's model and prompt
// caching setting, and thinking off, and its MaxTokens is cut to the fallback
// model's catalog MaxOutput when that is above zero and below req.MaxTokens.
// AnsweredModel reports the fallback's model until the next Stream call. The
// caller's req is not modified. A failure of the fallback is not followed by
// another attempt: its EventError is forwarded and its Stream error is
// returned.
//
// onFallback is called once. It is called before the fallback's first event is
// passed on, with OK true unless that event is an error; when the fallback
// passes no event it is called after Stream returns, with OK false.
func (pm *providerModel) streamFallback(ctx context.Context, req agent.Request, reason string, onEvent func(agent.Event)) error {
	fb := pm.fallback
	freq := req
	freq.Messages = withoutThinking(req.Messages)
	fpreq := buildRequest(freq, fb.model, pm.compatFor(fb.model), fb.promptCaching, provider.ThinkingOff)
	if limit := pm.cat().Lookup(fb.model).MaxOutput; limit > 0 && fpreq.MaxTokens > limit {
		fpreq.MaxTokens = limit
	}
	pm.setAnswered(fb.model, fb.endpoint)

	info := FallbackInfo{From: pm.endpoint, To: fb.endpoint, Model: fb.model, Reason: reason}
	notified := false
	notify := func(ok bool) {
		if notified {
			return
		}
		notified = true
		info.OK = ok
		if pm.onFallback != nil {
			pm.onFallback(info)
		}
	}

	// The reply is labelled with the fallback's api, not main's.
	fbOrigin := thinkingOrigin(fb.api)
	err := fb.p.Stream(ctx, fpreq, func(ev provider.StreamEvent) {
		ae, ok := providerEventToAgent(ev, fbOrigin)
		if !ok {
			return
		}
		notify(ae.Type != agent.EventError)
		onEvent(ae)
	})
	notify(false)
	return err
}

// withoutThinking returns a copy of msgs with every thinking block removed. A
// message left with no block is dropped, because the API refuses an empty
// message; dropping one can leave two messages of the same role next to each
// other, and they are not merged. The slices are new; msgs and its blocks are
// not modified.
func withoutThinking(msgs []agent.Message) []agent.Message {
	return filterThinking(msgs, func(*agent.Thinking) bool { return true })
}

// thinkingOrigin returns the agent.Thinking.Origin label for thinking made by an
// endpoint of the wire format api: empty for "" and for
// provider.APIAnthropicMessages, and the api name itself for any other value
// (provider.APIOpenAIChat today). A Messages endpoint's blocks stay unlabelled,
// so they are stored and replayed exactly as before the field existed. Labelling
// every other api fails safe: thinking from an adapter added later is already
// marked, so withoutForeignThinking drops it without a change here.
func thinkingOrigin(api string) string {
	if api == "" || api == provider.APIAnthropicMessages {
		return ""
	}
	return api
}

// withoutForeignThinking returns a copy of msgs without the thinking blocks
// that have a non-empty Origin, that is, the ones a non-Messages adapter made.
// The openai-chat adapter makes them from reasoning_content and <think> text
// (O33 says they are never echoed back), and after /model, a fallback or a
// resume they sit in a conversation now sent to a Messages endpoint, which has no
// signature to check them against. Every block with an empty Origin is kept,
// signed or not: a Messages endpoint can itself send an empty signature (the
// opencode qwen stream does), and that block must come back as it went out. A
// message left with no block is dropped, as withoutThinking does. msgs and its
// blocks are not modified.
func withoutForeignThinking(msgs []agent.Message) []agent.Message {
	return filterThinking(msgs, func(t *agent.Thinking) bool {
		return t.Origin != ""
	})
}

// filterThinking returns a copy of msgs without the thinking blocks for which
// drop returns true. A thinking block with no payload (nil Thinking) is always
// dropped, on every path, without calling drop: it carries nothing to send, and
// agentBlocksToProvider would otherwise send an empty block. A message left with
// no block is dropped. msgs and its blocks are not modified.
func filterThinking(msgs []agent.Message, drop func(*agent.Thinking) bool) []agent.Message {
	out := make([]agent.Message, 0, len(msgs))
	for _, m := range msgs {
		blocks := make([]agent.Block, 0, len(m.Content))
		for _, b := range m.Content {
			if b.Kind == agent.BlockThinking && (b.Thinking == nil || drop(b.Thinking)) {
				continue
			}
			blocks = append(blocks, b)
		}
		if len(blocks) == 0 {
			continue
		}
		m.Content = blocks
		out = append(out, m)
	}
	return out
}

// agentBlocksToProvider maps agent blocks to provider-neutral blocks.
func agentBlocksToProvider(in []agent.Block) []provider.Block {
	out := make([]provider.Block, len(in))
	for i, b := range in {
		switch b.Kind {
		case agent.BlockText:
			out[i] = provider.Block{Kind: provider.BlockText, Text: b.Text}
		case agent.BlockThinking:
			if b.Thinking != nil {
				out[i] = provider.Block{
					Kind: provider.BlockThinking,
					Thinking: &provider.Thinking{
						Text:      b.Thinking.Text,
						Signature: b.Thinking.Signature,
						Redacted:  b.Thinking.Redacted,
						Data:      b.Thinking.Data,
					},
				}
			}
		case agent.BlockToolCall:
			if b.ToolCall != nil {
				out[i] = provider.Block{
					Kind: provider.BlockToolCall,
					ToolCall: &provider.ToolCall{
						ID:    b.ToolCall.ID,
						Name:  b.ToolCall.Name,
						Input: b.ToolCall.Input,
					},
				}
			}
		case agent.BlockToolResult:
			if b.Result != nil {
				out[i] = provider.Block{
					Kind: provider.BlockToolResult,
					ToolResult: &provider.ToolResult{
						CallID:  b.Result.CallID,
						Content: b.Result.Content,
						IsError: b.Result.IsError,
					},
				}
			}
		}
	}
	return out
}

// providerEventToAgent maps a provider stream event to its agent event. Each
// provider.EventType is listed by name; a type with no agent counterpart
// (EventRetrying, and any value added later without a case here) returns false
// and the caller drops it, rather than converting it to an agent type by number.
// origin, from thinkingOrigin, becomes the Origin of a thinking block the event
// carries.
func providerEventToAgent(ev provider.StreamEvent, origin string) (agent.Event, bool) {
	ae := agent.Event{
		Text:       ev.Text,
		StopReason: string(ev.StopReason),
	}

	switch ev.Type {
	case provider.EventTextDelta:
		ae.Type = agent.EventTextDelta
	case provider.EventThinkingDelta:
		ae.Type = agent.EventThinkingDelta
	case provider.EventThinkingDone:
		ae.Type = agent.EventThinkingDone
		if ev.Thinking != nil {
			ae.Thinking = &agent.Thinking{
				Text:      ev.Thinking.Text,
				Signature: ev.Thinking.Signature,
				Redacted:  ev.Thinking.Redacted,
				Data:      ev.Thinking.Data,
				Origin:    origin,
			}
		}
	case provider.EventToolCallStart:
		ae.Type = agent.EventToolCallStart
		ae.ToolCall = agentToolCall(ev.ToolCall)
	case provider.EventToolCallDelta:
		ae.Type = agent.EventToolCallDelta
		ae.ToolCall = agentToolCall(ev.ToolCall)
	case provider.EventToolCallEnd:
		ae.Type = agent.EventToolCallEnd
		ae.ToolCall = agentToolCall(ev.ToolCall)
	case provider.EventMessageDone:
		ae.Type = agent.EventMessageDone
		if ev.Usage != nil {
			ae.Usage = &agent.Usage{
				InputTokens:      ev.Usage.InputTokens,
				OutputTokens:     ev.Usage.OutputTokens,
				CacheReadTokens:  ev.Usage.CacheReadTokens,
				CacheWriteTokens: ev.Usage.CacheWriteTokens,
			}
		}
	case provider.EventError:
		ae.Type = agent.EventError
		ae.Err = ev.Err
	default:
		return agent.Event{}, false
	}

	return ae, true
}

// agentToolCall copies a provider tool call; nil stays nil.
func agentToolCall(tc *provider.ToolCall) *agent.ToolCall {
	if tc == nil {
		return nil
	}
	return &agent.ToolCall{ID: tc.ID, Name: tc.Name, Input: tc.Input}
}

// parseThinkingLevel converts a configuration thinking value to a provider level.
func parseThinkingLevel(s string) provider.ThinkingLevel {
	switch strings.ToLower(s) {
	case "off":
		return provider.ThinkingOff
	case "low":
		return provider.ThinkingLow
	case "medium":
		return provider.ThinkingMedium
	case "high":
		return provider.ThinkingHigh
	default:
		return provider.ThinkingOff
	}
}
