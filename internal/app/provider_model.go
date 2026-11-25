// Package app wires the pieces together and routes between them.
//
// provider_model.go adapts a provider.Provider to the agent.Model interface so
// that the agent turn machinery can drive a real HTTP endpoint. It is wiring,
// not business logic: it only translates between the two type systems.
package app

import (
	"context"
	"strings"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
)

// providerModel adapts provider.Provider to agent.Model.
type providerModel struct {
	p provider.Provider
	// catalog resolves Info. Nil means the embedded catalog.
	catalog       *model.Catalog
	model         string
	promptCaching bool
	thinking      provider.ThinkingLevel
}

// Info returns capability information for the configured model, read from the
// catalog the adapter was built with, or the embedded one when that is nil.
func (pm *providerModel) Info() agent.ModelInfo {
	c := pm.catalog
	if c == nil {
		c = model.Embedded()
	}
	info := c.Lookup(pm.model)
	return agent.ModelInfo{
		ContextWindow: info.ContextWindow,
		MaxOutput:     info.MaxOutput,
	}
}

// Stream translates an agent.Request into a provider.Request, forwards events
// to the provider, and maps each provider.StreamEvent back into an agent.Event.
func (pm *providerModel) Stream(ctx context.Context, req agent.Request, onEvent func(agent.Event)) error {
	preq := provider.Request{
		Model:     pm.model,
		MaxTokens: req.MaxTokens,
		Thinking:  pm.thinking,
	}

	if req.System != "" {
		preq.System = []provider.SystemBlock{
			{Text: req.System, Cache: pm.promptCaching},
		}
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

	return pm.p.Stream(ctx, preq, func(ev provider.StreamEvent) {
		// An event with no agent counterpart, such as a retry event, is dropped
		// here. providerModel holds no logger; the Client that sends a retry event
		// writes its own "provider retry" debug line.
		if ae, ok := providerEventToAgent(ev); ok {
			onEvent(ae)
		}
	})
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
func providerEventToAgent(ev provider.StreamEvent) (agent.Event, bool) {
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
