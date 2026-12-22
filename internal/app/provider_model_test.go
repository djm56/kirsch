package app

import (
	"context"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/provider"
)

// TestProviderEventToAgentMapsUsage calls providerEventToAgent directly with
// provider events and checks how usage crosses into agent.Event. Every count
// differs from the others, so a dropped or swapped field fails. The subtests
// that expect no usage are the mirror of the first: usage is carried only by
// MessageDone, and only when the provider supplied it.
func TestProviderEventToAgentMapsUsage(t *testing.T) {
	u := provider.Usage{InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheWriteTokens: 44}

	t.Run("MessageDone carries all four counts", func(t *testing.T) {
		ev, _ := providerEventToAgent(provider.StreamEvent{Type: provider.EventMessageDone, Usage: &u}, "")
		want := agent.Usage{InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheWriteTokens: 44}
		if ev.Usage == nil || *ev.Usage != want {
			t.Errorf("MessageDone with usage: agent usage = %+v, want %+v", ev.Usage, want)
		}
	})

	t.Run("MessageDone without usage stays nil", func(t *testing.T) {
		ev, _ := providerEventToAgent(provider.StreamEvent{Type: provider.EventMessageDone}, "")
		if ev.Usage != nil {
			t.Errorf("MessageDone without usage: agent usage = %+v, want nil", ev.Usage)
		}
	})

	t.Run("a text delta never carries usage", func(t *testing.T) {
		ev, _ := providerEventToAgent(provider.StreamEvent{Type: provider.EventTextDelta, Text: "x", Usage: &u}, "")
		if ev.Usage != nil {
			t.Errorf("text delta: agent usage = %+v, want nil", ev.Usage)
		}
	})
}

// TestProviderEventToAgentMapsEveryType calls providerEventToAgent once for each
// provider.EventType, walking the values from zero up to provider.EventTypeLimit.
// Each type must be in the mapped table or the dropped set, so a value added
// below the limit with neither fails whatever String returns for it. A mapped
// type must land on its agent counterpart; a dropped one must be reported
// unmapped.
func TestProviderEventToAgentMapsEveryType(t *testing.T) {
	want := map[provider.EventType]agent.EventType{
		provider.EventTextDelta:     agent.EventTextDelta,
		provider.EventThinkingDelta: agent.EventThinkingDelta,
		provider.EventThinkingDone:  agent.EventThinkingDone,
		provider.EventToolCallStart: agent.EventToolCallStart,
		provider.EventToolCallDelta: agent.EventToolCallDelta,
		provider.EventToolCallEnd:   agent.EventToolCallEnd,
		provider.EventMessageDone:   agent.EventMessageDone,
		provider.EventError:         agent.EventError,
	}
	// Types that deliberately have no agent counterpart.
	dropped := map[provider.EventType]bool{provider.EventRetrying: true}
	for et := provider.EventTextDelta; et < provider.EventTypeLimit; et++ {
		wantType, mapped := want[et]
		if !mapped && !dropped[et] {
			t.Errorf("provider event type %d is neither in the mapped table nor the dropped set", int(et))
			continue
		}
		ae, ok := providerEventToAgent(provider.StreamEvent{Type: et}, "")
		if ok != mapped {
			t.Errorf("%v: ok = %v, want %v", et, ok, mapped)
			continue
		}
		if mapped && ae.Type != wantType {
			t.Errorf("%v: agent type = %v, want %v", et, ae.Type, wantType)
		}
	}
}

// TestProviderEventToAgentRetryingUnmapped calls providerEventToAgent with a
// retry event: it is reported unmapped, and the zero agent.Event it returns is
// not the usage event the old numeric cast produced. The mapped cases in
// TestProviderEventToAgentMapsEveryType are the positive control.
func TestProviderEventToAgentRetryingUnmapped(t *testing.T) {
	ae, ok := providerEventToAgent(provider.StreamEvent{Type: provider.EventRetrying, Retry: &provider.RetryInfo{Attempt: 1}}, "")
	if ok || ae.Type == agent.EventUsage {
		t.Fatalf("ok = %v, type = %v, want unmapped", ok, ae.Type)
	}
}

// retryingProvider is a provider.Provider that sends a retry event between two
// ordinary events.
type retryingProvider struct{}

// Stream sends a text delta, a retry event, then MessageDone.
func (retryingProvider) Stream(_ context.Context, _ provider.Request, onEvent func(provider.StreamEvent)) error {
	onEvent(provider.StreamEvent{Type: provider.EventTextDelta, Text: "hi"})
	onEvent(provider.StreamEvent{Type: provider.EventRetrying, Retry: &provider.RetryInfo{Attempt: 1, Wait: time.Second, Status: 529, Reason: "529"}})
	onEvent(provider.StreamEvent{Type: provider.EventMessageDone, StopReason: provider.StopEndTurn})
	return nil
}

// TestProviderModelStreamDropsRetryEvent calls providerModel.Stream, the adapter
// the agent drives, not a whole agent turn. The retry event never reaches the
// agent callback; the text delta and MessageDone sent through the same callback
// do, so an empty result cannot pass for a dropped event.
func TestProviderModelStreamDropsRetryEvent(t *testing.T) {
	pm := &providerModel{p: retryingProvider{}, model: "m"}
	var got []agent.Event
	err := pm.Stream(context.Background(), agent.Request{MaxTokens: 1}, func(e agent.Event) { got = append(got, e) })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if len(got) != 2 || got[0].Type != agent.EventTextDelta || got[0].Text != "hi" || got[1].Type != agent.EventMessageDone {
		t.Fatalf("agent events = %+v, want a text delta then MessageDone", got)
	}
}
