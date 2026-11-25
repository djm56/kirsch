package app

import (
	"math"
	"os"
	"path/filepath"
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

// userCatalog writes body as a models.toml under a temp dir and returns
// model.Load of it: the embedded catalog with the file's rows laid over it,
// built the way main builds the App's catalog. It never reads the real
// ~/.config.
func userCatalog(t *testing.T, body string) *model.Catalog {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := model.Load(path)
	if err != nil {
		t.Fatalf("model.Load: %v", err)
	}
	return c
}

// flatTestCatalog returns a catalog holding one flat-priced row named id.
func flatTestCatalog(t *testing.T, id string) *model.Catalog {
	t.Helper()
	return userCatalog(t, "[[model]]\nid = \""+id+"\"\ncontext_window = 128000\nmax_output = 4096\npricing = \"flat\"\n")
}

// overrideSonnet is a user row replacing claude-sonnet-5-5 with a distinctive
// window and rates, so a lookup through it cannot be mistaken for the embedded
// row (1000000 window; 2.0 in, 10.0 out, 0.1 read, 2.5 write).
const overrideSonnet = "[[model]]\nid = \"claude-sonnet-5-5\"\ncontext_window = 54321\nmax_output = 4321\n" +
	"pricing = \"per_token\"\ninput_per_mtok = 100\noutput_per_mtok = 200\ncache_read_per_mtok = 10\ncache_write_per_mtok = 20\n"

const sonnetID = "claude-sonnet-5-5"

// TestSetCatalogReplacesModelInfoDefault: after SetCatalog, the default
// a.modelInfo hook answers from the new catalog, not the embedded one. The
// embedded answer is read first as the control.
func TestSetCatalogReplacesModelInfoDefault(t *testing.T) {
	a := testApp(t, "repo-small", newCollector(-1))
	defer a.Close()
	if got := a.modelInfo(sonnetID).ContextWindow; got != model.Embedded().Lookup(sonnetID).ContextWindow {
		t.Fatalf("control: before SetCatalog the window = %d, want the embedded row's", got)
	}
	a.SetCatalog(userCatalog(t, overrideSonnet))
	if got := a.modelInfo(sonnetID).ContextWindow; got != 54321 {
		t.Errorf("after SetCatalog modelInfo window = %d, want 54321", got)
	}
}

// TestSetCatalogNilKeepsCurrentCatalog: SetCatalog(nil) is ignored, so the App
// keeps the catalog it had, whether embedded or one set earlier.
func TestSetCatalogNilKeepsCurrentCatalog(t *testing.T) {
	a := testApp(t, "repo-small", newCollector(-1))
	defer a.Close()
	a.SetCatalog(nil)
	if a.catalog != model.Embedded() {
		t.Error("SetCatalog(nil) on a fresh App replaced the embedded catalog")
	}
	c := userCatalog(t, overrideSonnet)
	a.SetCatalog(c)
	a.SetCatalog(nil)
	if a.catalog != c {
		t.Error("SetCatalog(nil) replaced the catalog set earlier")
	}
	if got := a.modelInfo(sonnetID).ContextWindow; got != 54321 {
		t.Errorf("after SetCatalog(nil) modelInfo window = %d, want 54321", got)
	}
}

// TestSetCatalogReachesActiveModelInfo: ActiveModelInfo reports the window of
// the user row that overrides the embedded one for the active endpoint's model.
func TestSetCatalogReachesActiveModelInfo(t *testing.T) {
	a := testApp(t, "repo-small", newCollector(-1))
	defer a.Close()
	ep := a.cfg.Provider.Endpoints[a.cfg.Provider.Default]
	ep.Model = sonnetID
	a.cfg.Provider.Endpoints[a.cfg.Provider.Default] = ep
	if got := a.ActiveModelInfo().ContextWindow; got != model.Embedded().Lookup(sonnetID).ContextWindow {
		t.Fatalf("control: before SetCatalog the window = %d, want the embedded row's", got)
	}
	a.SetCatalog(userCatalog(t, overrideSonnet))
	if got := a.ActiveModelInfo().ContextWindow; got != 54321 {
		t.Errorf("ActiveModelInfo window = %d, want 54321", got)
	}
}

// TestSetCatalogReachesRecordUsageCost: recordUsage prices the call at the new
// catalog's rates. The same call on an App with no SetCatalog is the control and
// prices at the embedded rates.
func TestSetCatalogReachesRecordUsageCost(t *testing.T) {
	usage := agent.Usage{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200, CacheWriteTokens: 100}
	cost := func(a *App) float64 {
		a.recordUsage(usage, sonnetID)
		a.storeMu.Lock()
		defer a.storeMu.Unlock()
		return a.sessionCostUSD
	}

	ctl := testApp(t, "repo-small", newCollector(-1))
	defer ctl.Close()
	wantEmbedded := (1000*2.0 + 500*10.0 + 200*0.1 + 100*2.5) / 1e6
	if got := cost(ctl); math.Abs(got-wantEmbedded) > 1e-12 {
		t.Fatalf("control: embedded cost = %v, want %v", got, wantEmbedded)
	}

	a := testApp(t, "repo-small", newCollector(-1))
	defer a.Close()
	a.SetCatalog(userCatalog(t, overrideSonnet))
	want := (1000*100.0 + 500*200.0 + 200*10.0 + 100*20.0) / 1e6
	if got := cost(a); math.Abs(got-want) > 1e-12 {
		t.Errorf("cost after SetCatalog = %v, want %v", got, want)
	}
}

// TestSetCatalogReachesSessionUsageMsg: buildSessionUsageMsg, which calls
// sessionUsageMsgFor, reports the cost state of the row in the new catalog. A
// flat row gives "flat"; the same id on the embedded catalog is the control and
// is unknown to it.
func TestSetCatalogReachesSessionUsageMsg(t *testing.T) {
	a := testApp(t, "repo-small", newCollector(-1))
	defer a.Close()
	if got := a.buildSessionUsageMsg("flat-test-model"); got.CostState != "unknown" || got.ModelKnown {
		t.Fatalf("control: embedded catalog gave {%q known=%v}, want {unknown false}", got.CostState, got.ModelKnown)
	}
	a.SetCatalog(flatTestCatalog(t, "flat-test-model"))
	if got := a.buildSessionUsageMsg("flat-test-model"); got.CostState != "flat" || !got.ModelKnown {
		t.Errorf("after SetCatalog got {%q known=%v}, want {flat true}", got.CostState, got.ModelKnown)
	}
	// sessionUsageMsgFor itself takes the row it is given.
	if got := sessionUsageMsgFor(1, 2, 3, 4, 0.5, model.Embedded().Lookup(sonnetID)); got.CostState != "per_token" || got.CostUSD != 0.5 {
		t.Errorf("sessionUsageMsgFor = {%q %v}, want {per_token 0.5}", got.CostState, got.CostUSD)
	}
}

// TestAppUsageEventMinimaxIsPerToken: minimax-m2.7 is a per-token row (operator
// decision 2026-11-25). A usage event through adaptTurnEvent prices at 0.30 in,
// 1.20 out, 0.06 cache read, 0.38 cache write per MTok, and nothing is left in
// CostUnknownTokens.
func TestAppUsageEventMinimaxIsPerToken(t *testing.T) {
	root := t.TempDir()
	a := testApp(t, "repo-small", newCollector(-1))
	defer a.Close()
	a.storeMu.Lock()
	a.layout = &session.Layout{Root: root}
	a.storeMu.Unlock()

	ev := agent.Event{Type: agent.EventUsage, Usage: &agent.Usage{
		InputTokens: 100, OutputTokens: 50, CacheReadTokens: 20, CacheWriteTokens: 10,
	}}
	var tb, th int64
	a.adaptTurnEvent(ev, &tb, &th, map[string]int64{}, "minimax-m2.7")

	u, err := session.ReadUsage(root)
	if err != nil {
		t.Fatalf("ReadUsage: %v", err)
	}
	want := (100*0.30 + 50*1.20 + 20*0.06 + 10*0.38) / 1e6
	if math.Abs(u.CostUSD-want) > 1e-12 {
		t.Errorf("CostUSD = %v, want %v", u.CostUSD, want)
	}
	if u.CostUnknownTokens != 0 {
		t.Errorf("CostUnknownTokens = %d, want 0", u.CostUnknownTokens)
	}
}

// TestProviderModelInfoCatalog: providerModel.Info reads the catalog it was
// built with, and falls back to the embedded one when that is nil. The same row
// read through each differs, so neither branch can pass for the other.
func TestProviderModelInfoCatalog(t *testing.T) {
	embedded := model.Embedded().Lookup(sonnetID)
	nilCat := &providerModel{model: sonnetID}
	if got := nilCat.Info(); got.ContextWindow != embedded.ContextWindow || got.MaxOutput != embedded.MaxOutput {
		t.Errorf("nil catalog Info = %+v, want the embedded figures %d/%d", got, embedded.ContextWindow, embedded.MaxOutput)
	}
	withCat := &providerModel{model: sonnetID, catalog: userCatalog(t, overrideSonnet)}
	if got := withCat.Info(); got.ContextWindow != 54321 || got.MaxOutput != 4321 {
		t.Errorf("catalog Info = %+v, want 54321/4321", got)
	}
}

// TestGetActiveModelCarriesTheAppCatalog: the providerModel GetActiveModel
// builds answers Info from the App's catalog. The provider builder is a fake,
// so no network is touched; the model's window is the override's. Submit builds
// its model through the same App.newProviderModel, so this test is what would
// catch that helper dropping the catalog (it does not drive Submit itself).
func TestGetActiveModelCarriesTheAppCatalog(t *testing.T) {
	a := testApp(t, "repo-small", newCollector(-1))
	defer a.Close()
	ep := a.cfg.Provider.Endpoints[a.cfg.Provider.Default]
	ep.Model = sonnetID
	a.cfg.Provider.Endpoints[a.cfg.Provider.Default] = ep
	a.providerBuilder = func(string, config.EndpointConfig, string, string, string, *telemetry.Logger) (provider.Provider, error) {
		return provider.NewFake(), nil
	}
	getenv := func(string) string { return "test-key" }

	if got := a.GetActiveModel(getenv).Info().ContextWindow; got != model.Embedded().Lookup(sonnetID).ContextWindow {
		t.Fatalf("control: before SetCatalog the window = %d, want the embedded row's", got)
	}
	a.SetCatalog(userCatalog(t, overrideSonnet))
	if got := a.GetActiveModel(getenv).Info().ContextWindow; got != 54321 {
		t.Errorf("GetActiveModel Info window = %d, want 54321", got)
	}
}

// userOnlyModel is a model id the embedded catalog does not hold, so the
// embedded catalog reports it unknown while a catalog built from userOnlyRow
// knows it.
const userOnlyModel = "user-only-model"

const userOnlyRow = "[[model]]\nid = \"" + userOnlyModel + "\"\ncontext_window = 64000\nmax_output = 4096\n" +
	"pricing = \"per_token\"\ninput_per_mtok = 100\noutput_per_mtok = 200\ncache_read_per_mtok = 10\ncache_write_per_mtok = 20\n"

// userOnlyConfig is the default config with endpoint's model set to
// userOnlyModel and endpoint made the default.
func userOnlyConfig(endpoint string) config.Config {
	cfg := config.Defaults()
	cfg.Provider.Default = endpoint
	ep := cfg.Provider.Endpoints[endpoint]
	ep.Model = userOnlyModel
	cfg.Provider.Endpoints[endpoint] = ep
	return cfg
}

// TestSetCatalogReachesCheckOnboarding: entry point App.CheckOnboarding. The
// opencode endpoint always sends a message, so the message arriving is the
// control for the flag. With a user-only model and no SetCatalog the flag is
// set (the embedded catalog does not know it); after SetCatalog with the row it
// is clear. A CheckOnboarding that read model.Embedded() would set it with and
// without SetCatalog.
func TestSetCatalogReachesCheckOnboarding(t *testing.T) {
	env := map[string]string{"KIRSCH_OPENCODE_API_KEY": "secret"}
	getenv := func(k string) string { return env[k] }
	unknown := func(withCatalog bool) bool {
		c := newCollector(1)
		a := testAppWithConfig(t, userOnlyConfig("opencode"), c)
		defer a.Close()
		if withCatalog {
			a.SetCatalog(userCatalog(t, userOnlyRow))
		}
		a.CheckOnboarding(getenv)
		return c.wait(t, 2*time.Second)[0].(tui.OnboardingStateMsg).UnknownModel
	}
	if !unknown(false) {
		t.Fatal("control: the embedded catalog knows the user-only model")
	}
	if unknown(true) {
		t.Error("after SetCatalog with the user-only row CheckOnboarding still sent UnknownModel")
	}
}

// TestSetCatalogReachesResumeLastSession: entry point App.ResumeLastSession.
// The log's usage is priced, and the SessionUsageMsg classified, from the App's
// catalog: a user-only per-token row gives override rates and per_token/known,
// where the embedded catalog (the control) gives zero cost, unknown and not known.
func TestSetCatalogReachesResumeLastSession(t *testing.T) {
	resume := func(withCatalog bool) (tui.SessionUsageMsg, float64) {
		stateDir := t.TempDir()
		cfg := userOnlyConfig("anthropic")
		cfg.Session.StorageDir = filepath.Join(stateDir, "sessions")
		c := newCollector(-1)
		a := testAppWithConfig(t, cfg, c)
		t.Cleanup(a.Close)
		if withCatalog {
			a.SetCatalog(userCatalog(t, userOnlyRow))
		}
		writeUsageLog(t, a, resumeUsageEvents, nil)
		if err := a.ResumeLastSession(); err != nil {
			t.Fatalf("ResumeLastSession: %v", err)
		}
		msg := sessionUsage(t, c, 1)[0]
		a.storeMu.Lock()
		defer a.storeMu.Unlock()
		return msg, a.sessionCostUSD
	}

	ctl, ctlCost := resume(false)
	if ctlCost != 0 || ctl.CostUSD != 0 || ctl.CostState != "unknown" || ctl.ModelKnown {
		t.Fatalf("control: embedded catalog gave cost %v, msg {%v %q known=%v}, want 0, {0 unknown false}", ctlCost, ctl.CostUSD, ctl.CostState, ctl.ModelKnown)
	}
	want := (3500*100.0 + 550*200.0 + 40*10.0 + 12*20.0) / 1e6
	got, cost := resume(true)
	if math.Abs(cost-want) > 1e-12 || math.Abs(got.CostUSD-want) > 1e-12 {
		t.Errorf("seeded cost = %v, message cost = %v, want %v from the override rates", cost, got.CostUSD, want)
	}
	if got.CostState != "per_token" || !got.ModelKnown {
		t.Errorf("message = {%q known=%v}, want {per_token true}", got.CostState, got.ModelKnown)
	}
}
