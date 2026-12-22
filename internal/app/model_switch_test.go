package app

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/tui"
)

// switchKeys is the environment lookup these tests install: DFLT_KEY and
// CHOSEN_KEY (mainRoleConfig's endpoints) resolve, THIRD_KEY does not.
func switchKeys(k string) string {
	switch k {
	case "DFLT_KEY", "CHOSEN_KEY":
		return "k"
	}
	return ""
}

// switchApp is an App over mainRoleConfig(false): "dflt" is the configured main
// and "chosen" is the other endpoint. Its provider builder records the endpoint
// it last built for and returns fake. getenv is installed with SetGetenv.
type switchApp struct {
	*App
	c     *collector
	fake  *provider.Fake
	built string
}

// newSwitchApp builds a switchApp whose collector waits for want messages.
func newSwitchApp(t *testing.T, want int) *switchApp {
	t.Helper()
	c := newCollector(want)
	a := testAppWithConfig(t, mainRoleConfig(false), c)
	t.Cleanup(a.Close)
	s := &switchApp{App: a, c: c, fake: provider.NewFake(provider.Turn{Text: "h"})}
	a.providerBuilder = recordingBuilder(&s.built, s.fake)
	a.SetGetenv(switchKeys)
	return s
}

// waitTurnsIdle blocks until no RunTurn goroutine is live.
func waitTurnsIdle(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		a.mu.Lock()
		live := a.turnsLive
		a.mu.Unlock()
		if live == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a turn is still live after 3s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// writeModelLog writes a session log holding one user message and then one
// model_changed event per {endpoint, model} pair, in order, and makes it the
// workspace's last session.
func writeModelLog(t *testing.T, a *App, choices ...[2]string) string {
	t.Helper()
	entries := make([]modelLogEntry, len(choices))
	for i, c := range choices {
		entries[i] = modelLogEntry{endpoint: c[0], model: c[1]}
	}
	return writeModelLogEntries(t, a, entries...)
}

// modelLogEntry is one model_changed event for writeModelLogEntries: discovered
// is the event's "discovered" flag.
type modelLogEntry struct {
	endpoint, model string
	discovered      bool
}

// writeModelLogEntries is writeModelLog for events that may carry the discovered
// flag.
func writeModelLogEntries(t *testing.T, a *App, entries ...modelLogEntry) string {
	t.Helper()
	root, err := a.stateRoot()
	if err != nil {
		t.Fatal(err)
	}
	layout, err := session.NewLayout(root, a.ws.CanonicalRoot)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := layout.CreateSession(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	s, err := session.New(path, session.WithCadence(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s.Record(agent.RecordAppend, userTextMessage("hello"))
	for _, e := range entries {
		s.RecordModelChanged(e.endpoint, e.model, e.discovered)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// liveLog flushes the App's open store and returns the lines of its file.
func liveLog(t *testing.T, a *App) []map[string]any {
	t.Helper()
	a.storeMu.Lock()
	store, layout, id := a.store, a.layout, a.currentSessionID
	a.storeMu.Unlock()
	if store == nil {
		t.Fatal("no session store is open")
	}
	if err := store.Flush(); err != nil {
		t.Fatal(err)
	}
	return readJSONLines(t, session.SessionPath(layout.Root, layout.Workspace, id))
}

// modelChangedLines returns the model_changed lines of lines.
func modelChangedLines(lines []map[string]any) []map[string]any {
	return linesOf(lines, "type", "model_changed")
}

// TestMainOverrideDrivesEachReader: entry points App.Submit, App.StatusInfo,
// App.ActiveModelInfo, App.CheckOnboarding and App.GetActiveModel. The config
// names "dflt" as main; the override (set through SetStartupMainEndpoint) names
// "chosen". The subtests Submit, StatusInfo, ActiveModelInfo, CheckOnboarding
// and GetActiveModel are one reader each and must use "chosen". The subtest
// "config is not written" reads nothing through the override: it checks that
// SetStartupMainEndpoint left the config's own main as it was.
func TestMainOverrideDrivesEachReader(t *testing.T) {
	t.Run("Submit", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		if err := s.SetStartupMainEndpoint("chosen"); err != nil {
			t.Fatal(err)
		}
		s.Submit("hello", switchKeys)
		waitTurnsIdle(t, s.App)
		if s.built != "chosen" {
			t.Errorf("provider built for %q, want chosen", s.built)
		}
		reqs := s.fake.Requests()
		if len(reqs) != 1 || reqs[0].Model != "claude-sonnet-5-5" {
			t.Errorf("requests = %+v, want one for claude-sonnet-5-5", reqs)
		}
	})
	t.Run("StatusInfo", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		_ = s.SetStartupMainEndpoint("chosen")
		got := s.StatusInfo(switchKeys)
		if got.Endpoint != "chosen" || got.BaseURLHost != "chosen.example" {
			t.Errorf("StatusInfo endpoint/host = %q/%q, want chosen/chosen.example", got.Endpoint, got.BaseURLHost)
		}
	})
	t.Run("ActiveModelInfo", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		_ = s.SetStartupMainEndpoint("chosen")
		got := s.ActiveModelInfo()
		if got.Endpoint != "chosen" || got.Model != "claude-sonnet-5-5" {
			t.Errorf("ActiveModelInfo = %+v, want chosen / claude-sonnet-5-5", got)
		}
	})
	t.Run("CheckOnboarding", func(t *testing.T) {
		s := newSwitchApp(t, 1)
		_ = s.SetStartupMainEndpoint("chosen")
		s.CheckOnboarding(func(string) string { return "" })
		ob, ok := s.c.wait(t, 2*time.Second)[0].(tui.OnboardingStateMsg)
		if !ok || ob.Endpoint != "chosen" {
			t.Errorf("onboarding = %+v, want endpoint chosen", ob)
		}
	})
	t.Run("GetActiveModel", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		_ = s.SetStartupMainEndpoint("chosen")
		pm, ok := s.GetActiveModel(switchKeys).(*providerModel)
		if !ok || s.built != "chosen" || pm.model != "claude-sonnet-5-5" {
			t.Errorf("GetActiveModel built %q, model %v", s.built, pm)
		}
	})
	t.Run("config is not written", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		_ = s.SetStartupMainEndpoint("chosen")
		if s.cfg.Models.Main != "" || s.cfg.MainEndpoint() != "dflt" {
			t.Errorf("config main = %q / %q after the override", s.cfg.Models.Main, s.cfg.MainEndpoint())
		}
	})
}

// TestResumeLastSessionPricesAtOverride: entry point App.ResumeLastSession over
// a log with usage events. The configured main is "dflt" (minimax-m3); the
// override is "chosen" (claude-sonnet-5-5). The resumed cost is the sum priced
// at the override's model, and the two models' prices differ.
func TestResumeLastSessionPricesAtOverride(t *testing.T) {
	s := newSwitchApp(t, -1)
	writeUsageLog(t, s.App, resumeUsageEvents, nil)
	if err := s.SetStartupMainEndpoint("chosen"); err != nil {
		t.Fatal(err)
	}
	if err := s.ResumeLastSession(); err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	price := func(id string) float64 {
		c, ok := s.catalog.Lookup(id).Cost(int64(resumeSumUsage.InputTokens), int64(resumeSumUsage.OutputTokens),
			int64(resumeSumUsage.CacheReadTokens), int64(resumeSumUsage.CacheWriteTokens))
		if !ok {
			t.Fatalf("control: no per-token price for %s", id)
		}
		return c
	}
	if math.Abs(price("minimax-m3")-price("claude-sonnet-5-5")) < 1e-12 {
		t.Fatal("control: the two models price the totals the same")
	}
	s.storeMu.Lock()
	got := s.sessionCostUSD
	s.storeMu.Unlock()
	if want := price("claude-sonnet-5-5"); math.Abs(got-want) > 1e-12 {
		t.Errorf("resumed cost = %v, want %v (priced at the override's model)", got, want)
	}
}

// TestSetStartupMainEndpointRefusesUnknown: entry point
// App.SetStartupMainEndpoint. An unknown endpoint is an error naming --model
// and leaves the main endpoint as configured.
func TestSetStartupMainEndpointRefusesUnknown(t *testing.T) {
	s := newSwitchApp(t, -1)
	err := s.SetStartupMainEndpoint("nope")
	if err == nil || err.Error() != `--model: unknown endpoint "nope"` {
		t.Errorf("error = %v", err)
	}
	if got := s.mainEndpoint(); got != "dflt" {
		t.Errorf("main after a refused flag = %q, want dflt", got)
	}
}

// TestModelFlagRecordedAsModelChanged: entry points App.StartNewSession and
// App.ResumeLastSession with --model applied. A new session's log and a
// resumed session's log each gain a model_changed line naming the flag's
// endpoint and its model. Control: a session started with no flag writes none.
func TestModelFlagRecordedAsModelChanged(t *testing.T) {
	want := map[string]any{"v": float64(1), "type": "model_changed", "endpoint": "chosen", "model": "claude-sonnet-5-5"}

	t.Run("new session", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		_ = s.SetStartupMainEndpoint("chosen")
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		got := modelChangedLines(liveLog(t, s.App))
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("model_changed lines = %v, want [%v]", got, want)
		}
	})
	t.Run("resumed session", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		writeModelLog(t, s.App)
		_ = s.SetStartupMainEndpoint("chosen")
		if err := s.ResumeLastSession(); err != nil {
			t.Fatal(err)
		}
		got := modelChangedLines(liveLog(t, s.App))
		if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
			t.Errorf("model_changed lines = %v, want [%v]", got, want)
		}
	})
	t.Run("no flag writes none", func(t *testing.T) {
		s := newSwitchApp(t, -1)
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		a := s.App
		a.storeMu.Lock()
		path := session.SessionPath(a.layout.Root, a.layout.Workspace, a.currentSessionID)
		a.storeMu.Unlock()
		if info, err := os.Stat(path); err != nil || info.Size() != 0 {
			t.Errorf("a new session with no flag should be an empty file; stat = %v, %v", info, err)
		}
	})
}

// TestResumeAppliesLastModelChanged: entry point App.ResumeLastSession, then
// App.Submit. The log holds two model_changed events, "dflt" then "chosen", so
// the last one differs from both the first and the configured main ("dflt").
// The resumed session's next request goes to "chosen" and carries its model,
// and the status bar gets a ModelChangedMsg for it.
func TestResumeAppliesLastModelChanged(t *testing.T) {
	s := newSwitchApp(t, 4) // resumed, transcript, ModelChanged, usage
	writeModelLog(t, s.App, [2]string{"dflt", "minimax-m3"}, [2]string{"chosen", "claude-sonnet-5-5"})
	if err := s.ResumeLastSession(); err != nil {
		t.Fatal(err)
	}
	msgs := s.c.wait(t, 2*time.Second)
	if i := firstMsgIndex(msgs, func(m any) bool { _, ok := m.(tui.ModelChangedMsg); return ok }); i < 0 {
		t.Errorf("no ModelChangedMsg among %v", msgs)
	} else if got := msgs[i].(tui.ModelChangedMsg); got.Endpoint != "chosen" || got.Model != "claude-sonnet-5-5" {
		t.Errorf("ModelChangedMsg = %+v", got)
	}

	s.Submit("next", switchKeys)
	waitTurnsIdle(t, s.App)
	reqs := s.fake.Requests()
	if s.built != "chosen" || len(reqs) != 1 || reqs[0].Model != "claude-sonnet-5-5" {
		t.Errorf("next request: built %q, requests %+v; want chosen / claude-sonnet-5-5", s.built, reqs)
	}
}

// TestResumeKeepsMainWhenRestoredEndpointUnusable: entry point
// App.ResumeLastSession, then App.Submit. A model_changed event naming an
// endpoint with no key, or one that no longer exists, is not applied: the next
// request goes to the configured main and the transcript gets the fixed
// notice. The "chosen" row with a key is the control, applied by the same path.
func TestResumeKeepsMainWhenRestoredEndpointUnusable(t *testing.T) {
	for _, tc := range []struct {
		name       string
		endpoint   string
		getenv     func(string) string
		wantBuilt  string
		wantNotice string
	}{
		{"key resolves (control)", "chosen", switchKeys, "chosen", ""},
		{"key missing", "chosen", func(k string) string {
			if k == "DFLT_KEY" {
				return "k"
			}
			return ""
		}, "dflt", "this session last used chosen, which is unavailable (no API key); using dflt"},
		{"endpoint gone", "gone", switchKeys, "dflt", "this session last used gone, which is unavailable (no such endpoint); using dflt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSwitchApp(t, 4)
			s.SetGetenv(tc.getenv)
			writeModelLog(t, s.App, [2]string{tc.endpoint, "m"})
			if err := s.ResumeLastSession(); err != nil {
				t.Fatal(err)
			}
			msgs := s.c.wait(t, 2*time.Second)
			notice := ""
			for _, m := range msgs {
				if n, ok := m.(tui.NoticeMsg); ok && n.Text != "session resumed" {
					notice = n.Text
				}
			}
			if notice != tc.wantNotice {
				t.Errorf("notice = %q, want %q", notice, tc.wantNotice)
			}
			s.Submit("next", switchKeys)
			waitTurnsIdle(t, s.App)
			if s.built != tc.wantBuilt {
				t.Errorf("provider built for %q, want %q", s.built, tc.wantBuilt)
			}
		})
	}
}

// TestModelFlagWinsOverResumedEvent: entry point App.ResumeLastSession, then
// App.Submit. The log's last model_changed names "chosen" and --model names
// "dflt"; the next request goes to "dflt", and the log's last model_changed
// line is the flag's. TestResumeAppliesLastModelChanged is the control: with no
// flag the same log sends the request to "chosen".
func TestModelFlagWinsOverResumedEvent(t *testing.T) {
	s := newSwitchApp(t, 3) // resumed, transcript, usage: the flag restores nothing
	writeModelLog(t, s.App, [2]string{"chosen", "claude-sonnet-5-5"})
	if err := s.SetStartupMainEndpoint("dflt"); err != nil {
		t.Fatal(err)
	}
	if err := s.ResumeLastSession(); err != nil {
		t.Fatal(err)
	}
	s.c.wait(t, 2*time.Second)
	s.Submit("next", switchKeys)
	waitTurnsIdle(t, s.App)
	if s.built != "dflt" {
		t.Errorf("provider built for %q, want dflt (the flag)", s.built)
	}
	got := modelChangedLines(liveLog(t, s.App))
	if len(got) < 2 || got[len(got)-1]["endpoint"] != "dflt" {
		t.Errorf("model_changed lines = %v, want the last to name dflt", got)
	}
}

// TestSetMainEndpoint: entry point App.SetMainEndpoint. Success sets the
// override, writes model_changed to the open store and sends a ModelChangedMsg;
// an unknown endpoint and a keyless one are refused with their fixed texts and
// change nothing.
func TestSetMainEndpoint(t *testing.T) {
	s := newSwitchApp(t, 1)
	s.cfg.Provider.Endpoints["third"] = config.EndpointConfig{APIKeyEnv: "THIRD_KEY", Model: "t-model"}
	if err := s.StartNewSession(); err != nil {
		t.Fatal(err)
	}

	if err := s.SetMainEndpoint("nope"); err == nil || err.Error() != `unknown endpoint "nope"` {
		t.Errorf("unknown endpoint: error = %v", err)
	}
	err := s.SetMainEndpoint("third")
	if err == nil || err.Error() != `no API key for endpoint "third" (set KIRSCH_THIRD_KEY or THIRD_KEY)` {
		t.Errorf("keyless endpoint: error = %v", err)
	}
	if got := s.mainEndpoint(); got != "dflt" {
		t.Fatalf("main after two refusals = %q, want dflt", got)
	}
	if n := len(modelChangedLines(liveLog(t, s.App))); n != 0 {
		t.Fatalf("a refusal wrote %d model_changed lines", n)
	}

	if err := s.SetMainEndpoint("chosen"); err != nil {
		t.Fatalf("SetMainEndpoint(chosen): %v", err)
	}
	if got := s.mainEndpoint(); got != "chosen" {
		t.Errorf("main = %q, want chosen", got)
	}
	got := modelChangedLines(liveLog(t, s.App))
	want := map[string]any{"v": float64(1), "type": "model_changed", "endpoint": "chosen", "model": "claude-sonnet-5-5"}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Errorf("model_changed lines = %v, want [%v]", got, want)
	}
	msg, ok := s.c.wait(t, 2*time.Second)[0].(tui.ModelChangedMsg)
	if !ok || msg.Endpoint != "chosen" || msg.Model != "claude-sonnet-5-5" || msg.ContextWindow == 0 {
		t.Errorf("sent %+v, want a ModelChangedMsg for chosen with a window", msg)
	}
}

// TestSetMainEndpointRefusedWhileBusy: entry point App.SetMainEndpoint during a
// turn started through App.Submit (the provider blocks inside its first
// event), and during a compaction (the compacting flag is set directly, because
// a real ManualCompact would need a seeded history), and while opMu is held, as
// NewSession holds it. Each returns ErrModelSwitchBusy and the main endpoint
// stays "dflt". Control: with none of them in effect the same call succeeds.
func TestSetMainEndpointRefusedWhileBusy(t *testing.T) {
	s := newSwitchApp(t, -1)
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	blocker := &scriptProvider{
		events: []provider.StreamEvent{evText("a"), usageDone(provider.Usage{InputTokens: 1, OutputTokens: 1})},
		afterEvent: func(i int) {
			if i == 0 {
				once.Do(func() { close(started) })
				<-release
			}
		},
	}
	s.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return blocker, nil
	}

	s.Submit("hello", switchKeys)
	<-started
	err := s.SetMainEndpoint("chosen")
	if err != ErrModelSwitchBusy {
		t.Errorf("during a turn: error = %v, want ErrModelSwitchBusy", err)
	}
	if err != nil && err.Error() != "cannot switch model while a turn or session operation is running" {
		t.Errorf("busy text = %q", err.Error())
	}
	if got := s.mainEndpoint(); got != "dflt" {
		t.Errorf("main after the refusal = %q, want dflt", got)
	}
	close(release)
	waitTurnsIdle(t, s.App)

	s.mu.Lock()
	s.compacting = true
	s.mu.Unlock()
	if err := s.SetMainEndpoint("chosen"); err != ErrModelSwitchBusy {
		t.Errorf("during a compaction: error = %v, want ErrModelSwitchBusy", err)
	}
	s.mu.Lock()
	s.compacting = false
	s.mu.Unlock()

	// Another session operation holds opMu (NewSession holds it throughout).
	s.opMu.Lock()
	if err := s.SetMainEndpoint("chosen"); err != ErrModelSwitchBusy {
		t.Errorf("while opMu is held: error = %v, want ErrModelSwitchBusy", err)
	}
	s.opMu.Unlock()
	if got := s.mainEndpoint(); got != "dflt" {
		t.Errorf("main after the refusals = %q, want dflt", got)
	}

	if err := s.SetMainEndpoint("chosen"); err != nil {
		t.Errorf("idle: error = %v, want nil (control)", err)
	}
}

// TestNewSessionRecordsTheOverride: entry points App.SetMainEndpoint and
// App.NewSession. A session started with /new while an override is set writes
// model_changed as its first event, so resuming it restores the choice.
func TestNewSessionRecordsTheOverride(t *testing.T) {
	s := newSwitchApp(t, -1)
	if err := s.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMainEndpoint("chosen"); err != nil {
		t.Fatal(err)
	}
	firstID := s.currentSessionID
	if err := s.NewSession(switchKeys); err != nil {
		t.Fatal(err)
	}
	if s.currentSessionID == firstID {
		t.Fatal("control: NewSession kept the session id")
	}
	got := modelChangedLines(liveLog(t, s.App))
	if len(got) != 1 || got[0]["endpoint"] != "chosen" {
		t.Errorf("new session's model_changed lines = %v, want one naming chosen", got)
	}
}

// TestModelChoices: entry point App.ModelChoices. Endpoints are listed in name
// order, the keyless one is left out (the presence of its neighbours is the
// control), and Current marks the main endpoint, following an override.
func TestModelChoices(t *testing.T) {
	s := newSwitchApp(t, -1)
	s.cfg.Provider.Endpoints["alpha"] = config.EndpointConfig{APIKeyEnv: "DFLT_KEY", Model: "a-model"}
	s.cfg.Provider.Endpoints["third"] = config.EndpointConfig{APIKeyEnv: "THIRD_KEY", Model: "t-model"}

	want := []Choice{
		{Endpoint: "alpha", Model: "a-model"},
		{Endpoint: "chosen", Model: "claude-sonnet-5-5"},
		{Endpoint: "dflt", Model: "minimax-m3", Current: true},
	}
	if got := s.ModelChoices(); !reflect.DeepEqual(got, want) {
		t.Errorf("choices = %+v, want %+v", got, want)
	}

	if err := s.SetMainEndpoint("chosen"); err != nil {
		t.Fatal(err)
	}
	want[2].Current, want[1].Current = false, true
	if got := s.ModelChoices(); !reflect.DeepEqual(got, want) {
		t.Errorf("choices after the switch = %+v, want %+v", got, want)
	}
}

// TestFallbackSkipsTheEffectiveMain: entry point App.GetActiveModel, whose
// attachFallback resolves the fallback. Config main is "dflt" and the fallback
// list is "chosen" then "alpha". With the override on "chosen" the fallback is
// "alpha" (the effective main is skipped); with no override it is "chosen"
// (control).
func TestFallbackSkipsTheEffectiveMain(t *testing.T) {
	for _, tc := range []struct {
		name     string
		override string
		want     string
	}{
		{"no override (control)", "", "chosen"},
		{"override on a fallback entry", "chosen", "alpha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSwitchApp(t, -1)
			s.cfg.Provider.Endpoints["alpha"] = config.EndpointConfig{APIKeyEnv: "DFLT_KEY", Model: "a-model"}
			s.cfg.Models.Fallback = []string{"chosen", "alpha"}
			if tc.override != "" {
				if err := s.SetStartupMainEndpoint(tc.override); err != nil {
					t.Fatal(err)
				}
			}
			pm, ok := s.GetActiveModel(switchKeys).(*providerModel)
			if !ok || pm.fallback == nil {
				t.Fatalf("GetActiveModel = %v, want a model with a fallback", pm)
			}
			if pm.fallback.endpoint != tc.want {
				t.Errorf("fallback = %q, want %q", pm.fallback.endpoint, tc.want)
			}
		})
	}
}

// TestModelChoicesAgreeWithSetMainEndpoint: entry points App.ModelChoices and
// App.SetMainEndpoint, under one lookup installed with SetGetenv. Every
// endpoint ModelChoices lists is accepted by SetMainEndpoint, and every one it
// leaves out is refused for its key ("third" has none, so the refusal is the
// control that the loop does reach a refusal).
func TestModelChoicesAgreeWithSetMainEndpoint(t *testing.T) {
	s := newSwitchApp(t, -1)
	s.cfg.Provider.Endpoints["alpha"] = config.EndpointConfig{APIKeyEnv: "DFLT_KEY", Model: "a-model"}
	s.cfg.Provider.Endpoints["third"] = config.EndpointConfig{APIKeyEnv: "THIRD_KEY", Model: "t-model"}
	listed := map[string]bool{}
	for _, c := range s.ModelChoices() {
		listed[c.Endpoint] = true
	}
	refused := 0
	for name := range s.cfg.Provider.Endpoints {
		err := s.SetMainEndpoint(name)
		switch {
		case listed[name] && err != nil:
			t.Errorf("%s is listed by ModelChoices but SetMainEndpoint refused it: %v", name, err)
		case !listed[name]:
			refused++
			if err == nil || !strings.Contains(err.Error(), "no API key") {
				t.Errorf("%s is not listed by ModelChoices but SetMainEndpoint gave %v, want a key refusal", name, err)
			}
		}
	}
	if refused == 0 {
		t.Error("control: no endpoint was left out of the listing, so disagreement could not show")
	}
}

// TestSetMainEndpointRefusedWhileResuming: entry points App.SetMainEndpoint
// and App.ResumeLastSession. The test holds storeMu so a Resume started in a
// goroutine takes opMu and then waits for storeMu: it is mid-run and blocked.
// It is detected by SetMainEndpoint naming the endpoint already in use, which
// returns before it touches storeMu, so the poll cannot deadlock against the
// held storeMu; that call is nil while Resume does not hold opMu and
// ErrModelSwitchBusy once it does. With Resume held, a switch to "chosen"
// returns ErrModelSwitchBusy and leaves the main endpoint as it was. After
// Resume returns the same switch succeeds (control).
func TestSetMainEndpointRefusedWhileResuming(t *testing.T) {
	s := newSwitchApp(t, -1)
	writeModelLog(t, s.App)

	s.storeMu.Lock()
	unlocked := false
	unlock := func() {
		if !unlocked {
			unlocked = true
			s.storeMu.Unlock()
		}
	}
	defer unlock()
	done := make(chan error, 1)
	go func() { done <- s.ResumeLastSession() }()

	held := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if errors.Is(s.SetMainEndpoint("dflt"), ErrModelSwitchBusy) {
			held = true
			break
		}
	}
	if !held {
		unlock()
		<-done
		t.Fatal("SetMainEndpoint never saw ResumeLastSession running: Resume does not hold opMu")
	}
	if err := s.SetMainEndpoint("chosen"); !errors.Is(err, ErrModelSwitchBusy) {
		t.Errorf("during Resume: error = %v, want ErrModelSwitchBusy", err)
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatalf("ResumeLastSession: %v", err)
	}
	if got := s.mainEndpoint(); got != "dflt" {
		t.Errorf("main after the refused switch and the resume = %q, want dflt", got)
	}
	if err := s.SetMainEndpoint("chosen"); err != nil {
		t.Errorf("after Resume returned: error = %v, want nil (control)", err)
	}
}

// TestSetMainEndpointCheckOrder: entry point App.SetMainEndpoint. The checks run
// in the order amendment 108 (3) states: the opMu try, existence, key, the
// no-op test, then the turn and compaction test. The compaction flag stands in
// for the turn test (the same condition in SetMainEndpoint).
//
//   - the current endpoint, dflt, with no key gets the key error, not nil;
//   - the current endpoint during a compaction gets nil, and the control, another
//     endpoint during the same compaction, gets ErrModelSwitchBusy;
//   - an unknown endpoint during a compaction gets the unknown-endpoint error;
//   - an unknown endpoint while opMu is held gets ErrModelSwitchBusy.
func TestSetMainEndpointCheckOrder(t *testing.T) {
	s := newSwitchApp(t, -1)
	s.SetGetenv(func(k string) string {
		if k == "CHOSEN_KEY" {
			return "k"
		}
		return ""
	})
	if err := s.SetMainEndpoint("dflt"); err == nil || !strings.Contains(err.Error(), `no API key for endpoint "dflt"`) {
		t.Errorf("current endpoint without a key: error = %v, want the key error", err)
	}

	s.SetGetenv(switchKeys)
	s.mu.Lock()
	s.compacting = true
	s.mu.Unlock()
	if err := s.SetMainEndpoint("dflt"); err != nil {
		t.Errorf("current endpoint during a compaction: error = %v, want nil", err)
	}
	if err := s.SetMainEndpoint("chosen"); err != ErrModelSwitchBusy {
		t.Errorf("control: another endpoint during a compaction: error = %v, want ErrModelSwitchBusy", err)
	}
	if err := s.SetMainEndpoint("nope"); err == nil || err.Error() != `unknown endpoint "nope"` {
		t.Errorf("unknown endpoint during a compaction: error = %v, want the unknown-endpoint error", err)
	}
	s.mu.Lock()
	s.compacting = false
	s.mu.Unlock()

	s.opMu.Lock()
	err := s.SetMainEndpoint("nope")
	s.opMu.Unlock()
	if err != ErrModelSwitchBusy {
		t.Errorf("unknown endpoint while opMu is held: error = %v, want ErrModelSwitchBusy", err)
	}
}

// TestSetMainEndpointToCurrentIsNoOp: entry point App.SetMainEndpoint. Naming
// the endpoint already in use (the configured main with no override, then the
// override itself) returns nil and writes no model_changed line and sends no
// message. The calls are ordered dflt (no-op), chosen (change), chosen
// (no-op), dflt (change). Each change sends a ModelChangedMsg and then the
// onboarding refresh (both endpoints are keyed with known models, so the
// refresh is an OnboardingClearMsg). Messages are delivered in order, so the
// messages being exactly chosen, clear, dflt, clear means neither no-op
// sent one, and the log holding model_changed lines for chosen and dflt only
// means neither wrote one.
func TestSetMainEndpointToCurrentIsNoOp(t *testing.T) {
	s := newSwitchApp(t, 4)
	if err := s.StartNewSession(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dflt", "chosen", "chosen", "dflt"} {
		if err := s.SetMainEndpoint(name); err != nil {
			t.Fatalf("SetMainEndpoint(%s): %v", name, err)
		}
	}
	msgs := s.c.wait(t, 2*time.Second)
	for i, want := range []string{"chosen", "", "dflt", ""} {
		if want == "" {
			if _, ok := msgs[i].(tui.OnboardingClearMsg); !ok {
				t.Errorf("message %d = %+v, want an OnboardingClearMsg", i, msgs[i])
			}
			continue
		}
		got, ok := msgs[i].(tui.ModelChangedMsg)
		if !ok || got.Endpoint != want {
			t.Errorf("message %d = %+v, want a ModelChangedMsg for %s", i, msgs[i], want)
		}
	}
	lines := modelChangedLines(liveLog(t, s.App))
	if len(lines) != 2 || lines[0]["endpoint"] != "chosen" || lines[1]["endpoint"] != "dflt" {
		t.Errorf("model_changed lines = %v, want chosen then dflt", lines)
	}
}

// onboardingSwitchApp is a switchApp that also has an "opencode" endpoint, with
// the key lookup resolving the variables named in keys and no others. It waits
// for want messages.
func onboardingSwitchApp(t *testing.T, want int, keys ...string) *switchApp {
	t.Helper()
	s := newSwitchApp(t, want)
	s.cfg.Provider.Endpoints["opencode"] = config.EndpointConfig{
		BaseURL: "https://oc.example", Auth: "x-api-key", APIKeyEnv: "OC_KEY", Model: "minimax-m3", Thinking: "off",
	}
	s.SetGetenv(func(k string) string {
		for _, name := range keys {
			if k == name {
				return "k"
			}
		}
		return ""
	})
	return s
}

// TestSetMainEndpointRefreshesOnboarding: entry point App.SetMainEndpoint. The
// message sent after the ModelChangedMsg is the onboarding state of the new
// main. One subtest per direction, each on its own App:
//
//   - keyless_to_keyed: dflt, the configured main, has no key (the lookup
//     resolves CHOSEN_KEY and OC_KEY only); switching to chosen sends an
//     OnboardingClearMsg, which removes the no-key hint;
//   - to_opencode: switching from dflt to opencode sends an OnboardingStateMsg
//     for "opencode" with a key (it asserts Endpoint and NoAPIKey only, not
//     ShowDataFlowNotice). It is the positive control for the clears: the same
//     path sends a state message when there is something to say;
//   - away_from_opencode: opencode is the main (set with
//     SetStartupMainEndpoint); switching to chosen sends an OnboardingClearMsg,
//     which removes the notice.
func TestSetMainEndpointRefreshesOnboarding(t *testing.T) {
	t.Run("keyless_to_keyed", func(t *testing.T) {
		s := onboardingSwitchApp(t, 2, "CHOSEN_KEY", "OC_KEY")
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMainEndpoint("chosen"); err != nil {
			t.Fatal(err)
		}
		msgs := s.c.wait(t, 2*time.Second)
		if _, ok := msgs[1].(tui.OnboardingClearMsg); !ok {
			t.Errorf("message after ModelChangedMsg = %+v, want an OnboardingClearMsg", msgs[1])
		}
	})
	t.Run("to_opencode", func(t *testing.T) {
		s := onboardingSwitchApp(t, 2, "DFLT_KEY", "CHOSEN_KEY", "OC_KEY")
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMainEndpoint("opencode"); err != nil {
			t.Fatal(err)
		}
		msgs := s.c.wait(t, 2*time.Second)
		if ob, ok := msgs[1].(tui.OnboardingStateMsg); !ok || ob.Endpoint != "opencode" || ob.NoAPIKey {
			t.Errorf("message after ModelChangedMsg = %+v, want an OnboardingStateMsg for opencode with a key", msgs[1])
		}
	})
	t.Run("away_from_opencode", func(t *testing.T) {
		s := onboardingSwitchApp(t, 2, "DFLT_KEY", "CHOSEN_KEY", "OC_KEY")
		if err := s.SetStartupMainEndpoint("opencode"); err != nil {
			t.Fatal(err)
		}
		if err := s.StartNewSession(); err != nil {
			t.Fatal(err)
		}
		if err := s.SetMainEndpoint("chosen"); err != nil {
			t.Fatal(err)
		}
		msgs := s.c.wait(t, 2*time.Second)
		if _, ok := msgs[1].(tui.OnboardingClearMsg); !ok {
			t.Errorf("message after ModelChangedMsg = %+v, want an OnboardingClearMsg", msgs[1])
		}
	})
}

// TestManualCompactUsesOverrideEndpoint: entry point App.ManualCompact over a
// seeded history on config.Defaults(), whose configured main is "opencode"
// (minimax-m3). The override, set with SetStartupMainEndpoint, names
// "anthropic" (claude-sonnet-5-5). The modelInfo seam gives the two models
// different MaxOutput and ContextWindow figures. The summary request must
// carry the override's model and its MaxOutput as max_tokens, and the window
// stored for /status must be the override's, so a ManualCompact that sized the
// call from the configured main would show minimax-m3's figures instead.
func TestManualCompactUsesOverrideEndpoint(t *testing.T) {
	rows := map[string]model.ModelInfo{
		"minimax-m3":        {ID: "minimax-m3", Known: true, ContextWindow: 40000, MaxOutput: 1000},
		"claude-sonnet-5-5": {ID: "claude-sonnet-5-5", Known: true, ContextWindow: 30000, MaxOutput: 2000},
	}
	dir := t.TempDir()
	cfg := config.Defaults()
	cfg.Session.StorageDir = filepath.Join(dir, "sessions")
	if cfg.MainEndpoint() != "opencode" || cfg.Provider.Endpoints["opencode"].Model != "minimax-m3" {
		t.Fatal("control: expected the configured main to be opencode with minimax-m3")
	}
	c := newCollector(-1)
	a := testAppWithConfig(t, cfg, c)
	t.Cleanup(a.Close)
	if err := a.SetStartupMainEndpoint("anthropic"); err != nil {
		t.Fatal(err)
	}
	a.modelInfo = func(id string) model.ModelInfo {
		if r, ok := rows[id]; ok {
			return r
		}
		t.Errorf("modelInfo called for unexpected model %q", id)
		return model.ModelInfo{ID: id}
	}
	fake := provider.NewFake(provider.Turn{Text: compactionSummary, Usage: summaryUsage})
	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return fake, nil
	}
	a.StartSession(getenvKey)
	e := &compactionEnv{t: t, a: a, c: c, fake: fake, dir: dir, model: "claude-sonnet-5-5"}
	e.seed(6, 15000)

	if msg := a.ManualCompact(getenvKey); msg.Outcome != tui.ManualCompactApplied {
		t.Fatalf("ManualCompact outcome = %#v, want applied", msg)
	}
	reqs := fake.Requests()
	if len(reqs) != 1 {
		t.Fatalf("provider received %d requests, want 1 (the summary call)", len(reqs))
	}
	if reqs[0].Model != "claude-sonnet-5-5" {
		t.Errorf("summary request model = %q, want claude-sonnet-5-5", reqs[0].Model)
	}
	if reqs[0].MaxTokens != rows["claude-sonnet-5-5"].MaxOutput {
		t.Errorf("summary request max_tokens = %d, want %d (the override model's MaxOutput)", reqs[0].MaxTokens, rows["claude-sonnet-5-5"].MaxOutput)
	}
	a.storeMu.Lock()
	window := a.lastContextWindow
	a.storeMu.Unlock()
	if window != rows["claude-sonnet-5-5"].ContextWindow {
		t.Errorf("stored context window = %d, want %d (the override model's)", window, rows["claude-sonnet-5-5"].ContextWindow)
	}
}

// TestSessionHoldingOnlyModelChangedIsAbandoned: entry points
// App.StartNewSession, App.NewSession and App.Close, over a workspace whose
// index already names an earlier session (writeModelLog). A session whose file
// holds only model_changed lines is removed by Close and the index goes back to
// the earlier session, as for a zero-byte file. Rows: no override (a
// zero-byte file, the control for the existing rule); --model on a new session;
// /new under an override, where both the replaced session and the new one
// hold only model_changed. The last row is the control for the new rule: a
// session under an override that also holds a user.message is kept and the
// index names it.
func TestSessionHoldingOnlyModelChangedIsAbandoned(t *testing.T) {
	for _, tc := range []struct {
		name     string
		override string
		newTwice bool
		message  bool
		wantKept bool
	}{
		{"no override (control)", "", false, false, false},
		{"model flag on a new session", "chosen", false, false, false},
		{"/new under an override", "chosen", true, false, false},
		{"override with a user message (control)", "chosen", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCollector(-1)
			a := testAppWithConfig(t, mainRoleConfig(false), c)
			prior := writeModelLog(t, a)
			root, err := a.stateRoot()
			if err != nil {
				t.Fatal(err)
			}
			layout, err := session.NewLayout(root, a.ws.CanonicalRoot)
			if err != nil {
				t.Fatal(err)
			}
			priorID, _, ok, err := layout.LastSession()
			if err != nil || !ok {
				t.Fatalf("control: the workspace has no prior session: %v", err)
			}
			if tc.override != "" {
				if err := a.SetStartupMainEndpoint(tc.override); err != nil {
					t.Fatal(err)
				}
			}
			if err := a.StartNewSession(); err != nil {
				t.Fatal(err)
			}
			a.storeMu.Lock()
			firstPath := session.SessionPath(a.layout.Root, a.layout.Workspace, a.currentSessionID)
			a.storeMu.Unlock()
			if tc.newTwice {
				if err := a.NewSession(switchKeys); err != nil {
					t.Fatal(err)
				}
			}
			a.storeMu.Lock()
			path := session.SessionPath(a.layout.Root, a.layout.Workspace, a.currentSessionID)
			id := a.currentSessionID
			if tc.message {
				a.store.Record(agent.RecordAppend, userTextMessage("hello"))
			}
			a.storeMu.Unlock()
			if tc.newTwice && path == firstPath {
				t.Fatal("control: NewSession kept the session file")
			}
			a.Close()

			_, err = os.Stat(path)
			if kept := err == nil; kept != tc.wantKept {
				t.Errorf("session file kept after Close = %v (stat error %v), want %v", kept, err, tc.wantKept)
			}
			if tc.newTwice {
				if _, err := os.Stat(firstPath); err == nil {
					t.Errorf("the session /new replaced is still on disk: %s", firstPath)
				}
			}
			if _, err := os.Stat(prior); err != nil {
				t.Errorf("the earlier session was lost: %v", err)
			}
			wantIndex := priorID
			if tc.wantKept {
				wantIndex = id
			}
			if got, _, _, _ := layout.LastSession(); got != wantIndex {
				t.Errorf("index names %q after Close, want %q", got, wantIndex)
			}
		})
	}
}
