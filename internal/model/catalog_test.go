package model

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// absFloat returns the absolute value of a float64.
func absFloat(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// writeUserFile writes content to a models.toml in a fresh temp dir and returns its path.
func writeUserFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "models.toml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write user file: %v", err)
	}
	return p
}

// mustLoad calls Load on a user file holding content and fails the test on error.
func mustLoad(t *testing.T, content string) *Catalog {
	t.Helper()
	c, err := Load(writeUserFile(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

// catalogOf builds a Catalog straight from rows, bypassing the TOML decoder, so
// the conservative-limit tests can use rows of any shape.
func catalogOf(rows ...ModelInfo) *Catalog {
	c := &Catalog{rows: map[string]ModelInfo{}}
	for _, r := range rows {
		c.rows[r.ID] = r
	}
	return c
}

// tableMinimum scans the catalog rows for the smallest ContextWindow and, among
// the rows holding it, the smallest MaxOutput. It is written independently of
// conservativeLimits so the two can disagree.
func tableMinimum(c *Catalog) (window, maxOut int) {
	window, maxOut = -1, -1
	for _, m := range c.rows {
		if window == -1 || m.ContextWindow < window {
			window, maxOut = m.ContextWindow, m.MaxOutput
			continue
		}
		if m.ContextWindow == window && m.MaxOutput < maxOut {
			maxOut = m.MaxOutput
		}
	}
	return window, maxOut
}

// TestEmbeddedParsesAndPinsIDs calls Embedded (which panics on a bad snapshot)
// and Rows, and pins the exact embedded id set.
func TestEmbeddedParsesAndPinsIDs(t *testing.T) {
	rows := Embedded().Rows()
	var got []string
	for _, r := range rows {
		got = append(got, r.ID)
	}
	want := []string{
		"claude-fable-5-1", "claude-haiku-4-5-20251001", "claude-opus-5-5",
		"claude-sonnet-5-5", "minimax-m3", "minimax-m3.1-flash",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Rows() ids = %v, want %v (sorted)", got, want)
	}
	for _, r := range rows {
		if !r.Known {
			t.Errorf("%s: Known = false on a catalog row", r.ID)
		}
	}
}

// TestEmbeddedRowFigures pins every field of every embedded row.
func TestEmbeddedRowFigures(t *testing.T) {
	tests := []ModelInfo{
		{ID: "claude-sonnet-5-5", ContextWindow: 1000000, MaxOutput: 128000, InputPerMTok: 2.0, OutputPerMTok: 10.0, CacheReadPerMTok: 0.1, CacheWritePerMTok: 2.5, Compat: Compat{BetweenTools: true}},
		{ID: "claude-opus-5-5", ContextWindow: 1000000, MaxOutput: 128000, InputPerMTok: 4.0, OutputPerMTok: 20.0, CacheReadPerMTok: 0.2, CacheWritePerMTok: 5.0, Compat: Compat{BetweenTools: true}},
		{ID: "claude-fable-5-1", ContextWindow: 1000000, MaxOutput: 128000, InputPerMTok: 10.0, OutputPerMTok: 50.0, CacheReadPerMTok: 0.25, CacheWritePerMTok: 12.5, Compat: Compat{BetweenTools: true}},
		{ID: "claude-haiku-4-5-20251001", ContextWindow: 200000, MaxOutput: 64000, InputPerMTok: 1.0, OutputPerMTok: 5.0, CacheReadPerMTok: 0.1, CacheWritePerMTok: 1.25},
		// minimax-m3's window is the 512000 cap (D-m3-context-cap), not the published 1000000.
		{ID: "minimax-m3", ContextWindow: 512000, MaxOutput: 131072, InputPerMTok: 0.30, OutputPerMTok: 1.20, CacheReadPerMTok: 0.06, CacheWritePerMTok: 0},
		{ID: "minimax-m3.1-flash", ContextWindow: 1000000, MaxOutput: 131072, InputPerMTok: 0.15, OutputPerMTok: 0.60, CacheReadPerMTok: 0.015, CacheWritePerMTok: 0, Unverified: true},
	}
	for _, want := range tests {
		t.Run(want.ID, func(t *testing.T) {
			got := Embedded().Lookup(want.ID)
			if !got.Known || got.Pricing != PricingPerToken {
				t.Fatalf("Known/Pricing = %v/%v, want true/PricingPerToken", got.Known, got.Pricing)
			}
			if got.ContextWindow != want.ContextWindow || got.MaxOutput != want.MaxOutput {
				t.Errorf("window/maxOutput = %d/%d, want %d/%d", got.ContextWindow, got.MaxOutput, want.ContextWindow, want.MaxOutput)
			}
			if got.Unverified != want.Unverified {
				t.Errorf("Unverified = %v, want %v", got.Unverified, want.Unverified)
			}
			if got.Compat != want.Compat {
				t.Errorf("Compat = %+v, want %+v", got.Compat, want.Compat)
			}
			for _, f := range []struct {
				name      string
				got, want float64
			}{
				{"InputPerMTok", got.InputPerMTok, want.InputPerMTok},
				{"OutputPerMTok", got.OutputPerMTok, want.OutputPerMTok},
				{"CacheReadPerMTok", got.CacheReadPerMTok, want.CacheReadPerMTok},
				{"CacheWritePerMTok", got.CacheWritePerMTok, want.CacheWritePerMTok},
			} {
				if absFloat(f.got-f.want) > 1e-12 {
					t.Errorf("%s = %v, want %v", f.name, f.got, f.want)
				}
			}
		})
	}
}

// TestUnknownModelFallback verifies unknown ids return the fallback row.
func TestUnknownModelFallback(t *testing.T) {
	c := Embedded()
	m := c.Lookup("unknown-future-model-xyz")
	if m.Known {
		t.Error("Unknown model should have Known = false")
	}
	// The literal is deliberate: the fallback window is 128000 whichever rows the
	// table holds, so a change to the table cannot move it by accident. The
	// control checks that the table's own minimum is above it, so the test
	// would fail if the cap were removed.
	if m.ContextWindow != 128000 {
		t.Errorf("Unknown model ContextWindow = %d, want 128000", m.ContextWindow)
	}
	if tableWindow, _ := tableMinimum(c); tableWindow <= 128000 {
		t.Errorf("control: the table minimum is %d, so this test cannot tell the cap from the table", tableWindow)
	}
	// The literal is deliberate: it pins the figure amendment 100 names.
	if m.MaxOutput != 16384 {
		t.Errorf("Unknown model MaxOutput = %d, want 16384", m.MaxOutput)
	}
	if m.Pricing != PricingUnknown {
		t.Errorf("Unknown model Pricing = %v, want PricingUnknown", m.Pricing)
	}
	if m.ID != "unknown-future-model-xyz" {
		t.Errorf("Unknown model ID = %q", m.ID)
	}
}

// TestPricingUnknownIsZeroValue verifies PricingUnknown is the zero value.
func TestPricingUnknownIsZeroValue(t *testing.T) {
	var zero Pricing
	if zero != PricingUnknown {
		t.Errorf("zero Pricing should be PricingUnknown, got %v", zero)
	}
	if (ModelInfo{}).Pricing != PricingUnknown {
		t.Errorf("zero ModelInfo.Pricing should be PricingUnknown")
	}
}

// TestCostPerTokenModel verifies cost with distinct, non-zero counts so a swapped price fails.
func TestCostPerTokenModel(t *testing.T) {
	m := Embedded().Lookup("claude-sonnet-5-5")
	// 1000*2.0 + 500*10.0 + 200*0.1 + 100*2.5 = 7270 -> 0.00727
	costUSD, ok := m.Cost(1000, 500, 200, 100)
	if !ok {
		t.Error("Cost should return ok=true for PricingPerToken model")
	}
	if absFloat(costUSD-0.00727) > 1e-10 {
		t.Errorf("Cost = %v, want 0.00727", costUSD)
	}
}

// TestCostFlatModel uses a flat row from a user file (no embedded row is flat any more).
func TestCostFlatModel(t *testing.T) {
	c := mustLoad(t, "[[model]]\nid = \"flat-test\"\ncontext_window = 1000\nmax_output = 100\npricing = \"flat\"\n")
	m := c.Lookup("flat-test")
	if m.Pricing != PricingFlat || !m.Known {
		t.Fatalf("control: flat-test Pricing/Known = %v/%v", m.Pricing, m.Known)
	}
	costUSD, ok := m.Cost(1000, 500, 200, 100)
	if ok || costUSD != 0 {
		t.Errorf("Cost = %v, %v; want 0, false for PricingFlat", costUSD, ok)
	}
}

// TestCostUnknownModel verifies cost is ok=false for an id not in the catalog.
func TestCostUnknownModel(t *testing.T) {
	m := Embedded().Lookup("unknown-model-xyz")
	costUSD, ok := m.Cost(1000, 500, 200, 100)
	if ok || costUSD != 0 {
		t.Errorf("Cost = %v, %v; want 0, false", costUSD, ok)
	}
}

// TestCostAllPerTokenModels checks the cost of every claude row for the same counts.
func TestCostAllPerTokenModels(t *testing.T) {
	tests := []struct {
		modelID  string
		wantCost float64
	}{
		{"claude-sonnet-5-5", 0.000727},
		{"claude-opus-5-5", 0.001454},
		{"claude-fable-5-1", 0.00363},
		{"claude-haiku-4-5-20251001", 0.0003645},
	}
	for _, tt := range tests {
		t.Run(tt.modelID, func(t *testing.T) {
			cost, ok := Embedded().Lookup(tt.modelID).Cost(100, 50, 20, 10)
			if !ok {
				t.Fatal("Cost should return ok=true for known per-token model")
			}
			if absFloat(cost-tt.wantCost) > 1e-10 {
				t.Errorf("Cost = %v, want %v", cost, tt.wantCost)
			}
		})
	}
}

// TestCostZeroTokens verifies cost is zero when all token counts are zero.
func TestCostZeroTokens(t *testing.T) {
	costUSD, ok := Embedded().Lookup("claude-sonnet-5-5").Cost(0, 0, 0, 0)
	if !ok || costUSD != 0 {
		t.Errorf("Cost = %v, %v; want 0, true", costUSD, ok)
	}
}

// TestConservativeBudgetEqualsTableMinimum checks the unknown-model budget
// against a minimum computed inside the test (held to the cap), and that a known
// model keeps its own window.
func TestConservativeBudgetEqualsTableMinimum(t *testing.T) {
	c := Embedded()
	wantWindow, wantOut := tableMinimum(c)
	wantWindow = min(wantWindow, UnknownModelMaxContextWindow)

	t.Run("unknown model gets the catalog minimum window and the fixed output limit", func(t *testing.T) {
		got := c.Lookup("an-id-that-is-not-in-the-table")
		if got.Known {
			t.Fatal("control: the id is in the catalog")
		}
		if got.ContextWindow != wantWindow || got.MaxOutput != UnknownModelMaxOutput {
			t.Errorf("window/maxOutput = %d/%d, want %d/%d", got.ContextWindow, got.MaxOutput, wantWindow, UnknownModelMaxOutput)
		}
		if c.ConservativeBudget() != wantWindow {
			t.Errorf("ConservativeBudget() = %d, want %d", c.ConservativeBudget(), wantWindow)
		}
		if c.ConservativeMaxOutput() != wantOut {
			t.Errorf("ConservativeMaxOutput() = %d, want %d", c.ConservativeMaxOutput(), wantOut)
		}
	})

	t.Run("known model keeps its own window", func(t *testing.T) {
		for id, row := range c.rows {
			got := c.Lookup(id)
			if got.ContextWindow != row.ContextWindow || got.MaxOutput != row.MaxOutput {
				t.Errorf("%s window/maxOutput = %d/%d, want its row %d/%d", id, got.ContextWindow, got.MaxOutput, row.ContextWindow, row.MaxOutput)
			}
		}
		if c.Lookup("claude-sonnet-5-5").ContextWindow == wantWindow {
			t.Error("control: claude-sonnet-5-5 has the minimum window, so this cannot tell its own window from the fallback")
		}
	})
}

// TestConservativeBudgetFollowsTheTable uses synthetic catalogs, so the figure
// cannot be a constant that merely equals today's rows.
func TestConservativeBudgetFollowsTheTable(t *testing.T) {
	t.Run("a smaller row lowers the budget", func(t *testing.T) {
		c := catalogOf(
			ModelInfo{ID: "big", Known: true, ContextWindow: 500000, MaxOutput: 9000},
			ModelInfo{ID: "small", Known: true, ContextWindow: 50000, MaxOutput: 1234},
		)
		got := c.Lookup("neither")
		if got.ContextWindow != 50000 || got.MaxOutput != UnknownModelMaxOutput {
			t.Errorf("window/maxOutput = %d/%d, want 50000/%d", got.ContextWindow, got.MaxOutput, UnknownModelMaxOutput)
		}
		if c.ConservativeMaxOutput() != 1234 {
			t.Errorf("ConservativeMaxOutput() = %d, want 1234", c.ConservativeMaxOutput())
		}
	})

	t.Run("a minimum above the cap is held to 128000 whatever its size", func(t *testing.T) {
		c := catalogOf(
			ModelInfo{ID: "a", Known: true, ContextWindow: 2000000, MaxOutput: 70000},
			ModelInfo{ID: "b", Known: true, ContextWindow: 3000000, MaxOutput: 80000},
		)
		got := c.Lookup("neither")
		if got.ContextWindow != 128000 || got.MaxOutput != UnknownModelMaxOutput {
			t.Errorf("window/maxOutput = %d/%d, want 128000/%d", got.ContextWindow, got.MaxOutput, UnknownModelMaxOutput)
		}
		if c.ConservativeMaxOutput() != 70000 {
			t.Errorf("ConservativeMaxOutput() = %d, want 70000", c.ConservativeMaxOutput())
		}
	})

	t.Run("a minimum row of exactly 128000 is the cap itself", func(t *testing.T) {
		c := catalogOf(ModelInfo{ID: "only", Known: true, ContextWindow: 128000, MaxOutput: 4096})
		if got := c.Lookup("neither"); got.ContextWindow != 128000 {
			t.Errorf("window = %d, want 128000", got.ContextWindow)
		}
	})

	t.Run("a minimum row of exactly one million keeps its MaxOutput", func(t *testing.T) {
		c := catalogOf(ModelInfo{ID: "only", Known: true, ContextWindow: 1000000, MaxOutput: 128000})
		got := c.Lookup("neither")
		if got.ContextWindow != 128000 || got.MaxOutput != UnknownModelMaxOutput {
			t.Errorf("window/maxOutput = %d/%d, want 128000/%d", got.ContextWindow, got.MaxOutput, UnknownModelMaxOutput)
		}
		if c.ConservativeMaxOutput() != 128000 {
			t.Errorf("ConservativeMaxOutput() = %d, want 128000", c.ConservativeMaxOutput())
		}
	})

	t.Run("a tie on the window takes the smaller MaxOutput whatever the map order", func(t *testing.T) {
		c := catalogOf(
			ModelInfo{ID: "x", Known: true, ContextWindow: 100000, MaxOutput: 8000},
			ModelInfo{ID: "y", Known: true, ContextWindow: 100000, MaxOutput: 2000},
			ModelInfo{ID: "z", Known: true, ContextWindow: 100000, MaxOutput: 5000},
		)
		for i := 0; i < 200; i++ {
			if got := c.ConservativeMaxOutput(); got != 2000 {
				t.Fatalf("run %d: ConservativeMaxOutput() = %d, want 2000", i, got)
			}
		}
	})

	t.Run("an empty catalog returns 0", func(t *testing.T) {
		c := catalogOf()
		if c.ConservativeBudget() != 0 || c.ConservativeMaxOutput() != 0 {
			t.Errorf("empty catalog budget/maxOutput = %d/%d, want 0/0", c.ConservativeBudget(), c.ConservativeMaxOutput())
		}
	})
}

// TestCostStateStrings pins the three strings the TUI receives.
func TestCostStateStrings(t *testing.T) {
	for _, tc := range []struct {
		p    Pricing
		want string
	}{
		{PricingPerToken, "per_token"},
		{PricingFlat, "flat"},
		{PricingUnknown, "unknown"},
	} {
		if got := CostState(tc.p); got != tc.want {
			t.Errorf("CostState(%v) = %q, want %q", tc.p, got, tc.want)
		}
	}
}

// TestLoadWithoutUserFile covers the two no-user-file cases through Load: an
// empty path and a path that does not exist.
func TestLoadWithoutUserFile(t *testing.T) {
	for name, path := range map[string]string{
		"empty path":   "",
		"missing file": filepath.Join(t.TempDir(), "absent.toml"),
	} {
		t.Run(name, func(t *testing.T) {
			c, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if want := len(Embedded().Rows()); len(c.Rows()) != want {
				t.Errorf("rows = %d, want the %d embedded rows", len(c.Rows()), want)
			}
		})
	}
}

// TestLoadUnreadablePathIsError uses a directory as the path: a read error that
// is not "not exist" must be returned, naming the path.
func TestLoadUnreadablePathIsError(t *testing.T) {
	dir := t.TempDir()
	_, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("Load(dir) error = %v, want one naming %q", err, dir)
	}
}

// TestLoadDecodesEveryField decodes a user row carrying every key and checks
// every ModelInfo field, including unverified and compat.
func TestLoadDecodesEveryField(t *testing.T) {
	c := mustLoad(t, `
[[model]]
id = "full-row"
context_window = 90000
max_output = 9000
pricing = "per_token"
input_per_mtok = 1.5
output_per_mtok = 7.5
cache_read_per_mtok = 0.25
cache_write_per_mtok = 1.75
unverified = true
source = "https://example.invalid/prices"
[model.compat]
between_tools = true
no_parallel_tools = true
strict_tools = true
max_tokens_field = "max_completion_tokens"
`)
	got := c.Lookup("full-row")
	want := ModelInfo{
		ID: "full-row", Known: true, ContextWindow: 90000, MaxOutput: 9000,
		Pricing: PricingPerToken, InputPerMTok: 1.5, OutputPerMTok: 7.5,
		CacheReadPerMTok: 0.25, CacheWritePerMTok: 1.75, Unverified: true,
		Compat: Compat{BetweenTools: true, NoParallelTools: true, StrictTools: true, MaxTokensField: "max_completion_tokens"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decoded row = %+v, want %+v", got, want)
	}
}

// TestLoadUserRowOverridesEmbedded checks a user row replaces the whole embedded
// row with its id: every field of the user row wins, including those the user
// row leaves at zero.
func TestLoadUserRowOverridesEmbedded(t *testing.T) {
	c := mustLoad(t, `
[[model]]
id = "claude-sonnet-5-5"
context_window = 50000
max_output = 5000
pricing = "flat"
`)
	got := c.Lookup("claude-sonnet-5-5")
	want := ModelInfo{ID: "claude-sonnet-5-5", Known: true, ContextWindow: 50000, MaxOutput: 5000, Pricing: PricingFlat}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("overridden row = %+v, want %+v", got, want)
	}
	if want := len(Embedded().Rows()); len(c.Rows()) != want {
		t.Errorf("rows = %d, want %d (override adds no row)", len(c.Rows()), want)
	}
	// Positive control: an embedded row the user did not name is untouched.
	if o := c.Lookup("claude-opus-5-5"); o.InputPerMTok != 4.0 {
		t.Errorf("claude-opus-5-5 InputPerMTok = %v, want 4.0 untouched", o.InputPerMTok)
	}
	// The embedded catalog itself must not have been modified by Load.
	if Embedded().Lookup("claude-sonnet-5-5").Pricing != PricingPerToken {
		t.Error("Load modified the shared embedded catalog")
	}
}

// TestLoadUserRowWithNewIDIsAdded checks an added row appears and the embedded rows stay.
func TestLoadUserRowWithNewIDIsAdded(t *testing.T) {
	c := mustLoad(t, "[[model]]\nid = \"brand-new\"\ncontext_window = 64000\nmax_output = 8000\npricing = \"unknown\"\n")
	if got := c.Lookup("brand-new"); !got.Known || got.ContextWindow != 64000 || got.Pricing != PricingUnknown {
		t.Errorf("brand-new = %+v, want a known unknown-priced 64000 row", got)
	}
	if want := len(Embedded().Rows()) + 1; len(c.Rows()) != want {
		t.Errorf("rows = %d, want %d (embedded rows plus the new one)", len(c.Rows()), want)
	}
	if !c.Lookup("claude-opus-5-5").Known {
		t.Error("embedded row lost after adding a user row")
	}
}

// TestLoadUserRowChangesConservativeBudget checks that user rows count toward the budget.
func TestLoadUserRowChangesConservativeBudget(t *testing.T) {
	c := mustLoad(t, "[[model]]\nid = \"tiny\"\ncontext_window = 8000\nmax_output = 800\npricing = \"unknown\"\n")
	if c.ConservativeBudget() != 8000 || c.ConservativeMaxOutput() != 800 {
		t.Errorf("budget/maxOutput = %d/%d, want 8000/800", c.ConservativeBudget(), c.ConservativeMaxOutput())
	}
	if got := c.Lookup("not-there"); got.ContextWindow != 8000 {
		t.Errorf("unknown-model window = %d, want 8000", got.ContextWindow)
	}
	// Control: the embedded catalog's budget is larger, so the change came from the user row.
	if Embedded().ConservativeBudget() <= 8000 {
		t.Error("control: embedded budget is not above 8000")
	}
}

// userFileName is the relative path TestLoadErrors loads. No catalog field name
// or error word is a substring of it.
const userFileName = "zz.toml"

// TestLoadErrors drives Load with a file for each rule and checks the error
// names the file path and, in the message with the path removed, the offending
// field or value. The expected text of the context_window and max_output cases
// is the wording of their own > 0 guards, so another rule's message cannot
// satisfy them.
func TestLoadErrors(t *testing.T) {
	const ok = "context_window = 1000\nmax_output = 100\n"
	tests := []struct {
		name    string
		content string
		want    []string // every substring the error must contain
	}{
		{"syntax error names the line", "[[model]]\nid = \n", []string{"line 2"}},
		{"unknown top-level key", "bogus = 1\n", []string{"unknown key", "bogus"}},
		{"unknown row key", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"unknown\"\nflavour = \"x\"\n", []string{"unknown key", "flavour"}},
		{"missing id", "[[model]]\n" + ok + "pricing = \"unknown\"\n", []string{"id is required"}},
		{"duplicate id", "[[model]]\nid = \"d\"\n" + ok + "pricing = \"unknown\"\n[[model]]\nid = \"d\"\n" + ok + "pricing = \"unknown\"\n", []string{"duplicate id", "\"d\""}},
		{"missing context_window", "[[model]]\nid = \"a\"\nmax_output = 100\npricing = \"unknown\"\n", []string{"context_window must be > 0", "got 0"}},
		{"zero context_window", "[[model]]\nid = \"a\"\ncontext_window = 0\nmax_output = 100\npricing = \"unknown\"\n", []string{"context_window must be > 0", "got 0"}},
		{"negative context_window", "[[model]]\nid = \"a\"\ncontext_window = -5\nmax_output = 1\npricing = \"unknown\"\n", []string{"context_window must be > 0", "-5"}},
		{"missing max_output", "[[model]]\nid = \"a\"\ncontext_window = 1000\npricing = \"unknown\"\n", []string{"max_output must be > 0", "got 0"}},
		{"zero max_output", "[[model]]\nid = \"a\"\ncontext_window = 1000\nmax_output = 0\npricing = \"unknown\"\n", []string{"max_output must be > 0", "got 0"}},
		{"negative max_output", "[[model]]\nid = \"a\"\ncontext_window = 1000\nmax_output = -7\npricing = \"unknown\"\n", []string{"max_output must be > 0", "-7"}},
		{"max_output above context_window", "[[model]]\nid = \"a\"\ncontext_window = 1000\nmax_output = 1001\npricing = \"unknown\"\n", []string{"max_output", "1001", "context_window"}},
		{"missing pricing", "[[model]]\nid = \"a\"\n" + ok, []string{"pricing must be", "got \"\""}},
		{"bad pricing value", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"free-lunch\"\n", []string{"pricing must be", "free-lunch"}},
		{"per_token missing input", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\noutput_per_mtok = 1\ncache_read_per_mtok = 0\ncache_write_per_mtok = 0\n", []string{"input_per_mtok", "required"}},
		{"per_token missing output", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\ncache_read_per_mtok = 0\ncache_write_per_mtok = 0\n", []string{"output_per_mtok", "required"}},
		{"per_token missing cache read", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 1\ncache_write_per_mtok = 0\n", []string{"cache_read_per_mtok", "required"}},
		{"per_token missing cache write", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 1\ncache_read_per_mtok = 0\n", []string{"cache_write_per_mtok", "required"}},
		{"per_token zero input", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 0\noutput_per_mtok = 1\ncache_read_per_mtok = 0\ncache_write_per_mtok = 0\n", []string{"input_per_mtok", "> 0"}},
		{"per_token zero output", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 0\ncache_read_per_mtok = 0\ncache_write_per_mtok = 0\n", []string{"output_per_mtok", "> 0"}},
		{"per_token negative cache read", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 1\ncache_read_per_mtok = -0.5\ncache_write_per_mtok = 0\n", []string{"cache_read_per_mtok", "-0.5"}},
		{"per_token negative cache write", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 1\ncache_read_per_mtok = 0\ncache_write_per_mtok = -2\n", []string{"cache_write_per_mtok", "-2"}},
		{"flat with a rate", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"flat\"\ninput_per_mtok = 1\n", []string{"input_per_mtok must be absent or 0", "\"flat\""}},
		{"unknown with a rate", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"unknown\"\ncache_write_per_mtok = 3\n", []string{"cache_write_per_mtok must be absent or 0", "\"unknown\""}},
		{"per_token nan input", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = nan\noutput_per_mtok = 1\ncache_read_per_mtok = 0\ncache_write_per_mtok = 0\n", []string{"input_per_mtok must be a finite number", "NaN"}},
		{"per_token inf output", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = inf\ncache_read_per_mtok = 0\ncache_write_per_mtok = 0\n", []string{"output_per_mtok must be a finite number", "+Inf"}},
		{"per_token negative inf cache read", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 1\ncache_read_per_mtok = -inf\ncache_write_per_mtok = 0\n", []string{"cache_read_per_mtok must be a finite number", "-Inf"}},
		{"per_token nan cache write", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 1\ncache_read_per_mtok = 0\ncache_write_per_mtok = nan\n", []string{"cache_write_per_mtok must be a finite number", "NaN"}},
		{"flat nan rate", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"flat\"\ninput_per_mtok = nan\n", []string{"input_per_mtok must be a finite number", "NaN"}},
		{"per_token rate above ceiling", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"per_token\"\ninput_per_mtok = 1\noutput_per_mtok = 1e308\ncache_read_per_mtok = 0\ncache_write_per_mtok = 0\n", []string{"output_per_mtok must be <= 1000000, got 1e+308"}},
		{"flat rate above ceiling reports the ceiling, not the flat-rate rule", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"flat\"\ncache_read_per_mtok = 1000001\n", []string{"cache_read_per_mtok must be <= 1000000, got 1000001"}},
		{"unknown inf rate", "[[model]]\nid = \"a\"\n" + ok + "pricing = \"unknown\"\noutput_per_mtok = inf\n", []string{"output_per_mtok must be a finite number", "+Inf"}},
	}
	// The file is read through a relative path, so the path in the error is
	// userFileName and no test name or temp directory can leak a field name
	// into it. The path is then stripped from the message before the wanted
	// substrings are matched, so a substring can only match the message itself.
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(userFileName, []byte(tc.content), 0o600); err != nil {
				t.Fatalf("write user file: %v", err)
			}
			c, err := Load(userFileName)
			if err == nil {
				t.Fatalf("Load succeeded (%d rows), want an error", len(c.Rows()))
			}
			if !strings.Contains(err.Error(), userFileName) {
				t.Errorf("error %q does not name the file path %q", err, userFileName)
			}
			msg := strings.ReplaceAll(err.Error(), userFileName, "")
			for _, w := range tc.want {
				if strings.Contains(userFileName, w) {
					t.Fatalf("test bug: want %q occurs in the path %q, so it proves nothing about the message", w, userFileName)
				}
				if !strings.Contains(msg, w) {
					t.Errorf("error message %q (path removed) does not mention %q", msg, w)
				}
			}
		})
	}
}

// TestLoadAcceptsBoundaryValues loads, through Load, rows that sit on the
// accept side of validate's rules: a flat row with max_output equal to
// context_window and rates set to an explicit 0, an unknown row with rates set
// to an explicit 0, and a per-token row whose input rate is exactly
// MaxRatePerMTok.
func TestLoadAcceptsBoundaryValues(t *testing.T) {
	c := mustLoad(t, `
[[model]]
id = "edge"
context_window = 1000
max_output = 1000
pricing = "flat"
input_per_mtok = 0
cache_write_per_mtok = 0

[[model]]
id = "edge-unknown"
context_window = 1000
max_output = 100
pricing = "unknown"
output_per_mtok = 0
cache_read_per_mtok = 0
`)
	if got := c.Lookup("edge"); !got.Known || got.MaxOutput != 1000 || got.Pricing != PricingFlat {
		t.Errorf("edge = %+v", got)
	}
	if got := c.Lookup("edge-unknown"); !got.Known || got.Pricing != PricingUnknown {
		t.Errorf("edge-unknown = %+v", got)
	}

	top := mustLoad(t, `
[[model]]
id = "top"
context_window = 1000
max_output = 100
pricing = "per_token"
input_per_mtok = 1000000
output_per_mtok = 999999
cache_read_per_mtok = 999998
cache_write_per_mtok = 999997
`)
	// The rates differ from one another, with input_per_mtok at the ceiling, so
	// a swapped accessor in rateFields shows as a wrong field.
	got := top.Lookup("top")
	if !got.Known || got.InputPerMTok != MaxRatePerMTok || got.OutputPerMTok != 999999 ||
		got.CacheReadPerMTok != 999998 || got.CacheWritePerMTok != 999997 {
		t.Errorf("top = %+v, want rates 1000000, 999999, 999998, 999997", got)
	}
}

// TestFormatRate checks formatRate below 1e15, where it prints a plain decimal,
// and from 1e15 up, where it prints the exponent form.
func TestFormatRate(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want string
	}{
		{1000000, "1000000"},
		{5e14, "500000000000000"},
		{1e15, "1e+15"},
		{1e308, "1e+308"},
	} {
		if got := formatRate(tc.in); got != tc.want {
			t.Errorf("formatRate(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestRowsSortedByID checks Rows() order over a catalog whose map order is random.
func TestRowsSortedByID(t *testing.T) {
	c := mustLoad(t, "[[model]]\nid = \"aaa\"\ncontext_window = 10\nmax_output = 1\npricing = \"unknown\"\n[[model]]\nid = \"zzz\"\ncontext_window = 10\nmax_output = 1\npricing = \"unknown\"\n")
	rows := c.Rows()
	for i := 1; i < len(rows); i++ {
		if rows[i-1].ID >= rows[i].ID {
			t.Fatalf("Rows() not sorted at %d: %q then %q", i, rows[i-1].ID, rows[i].ID)
		}
	}
	if rows[0].ID != "aaa" || rows[len(rows)-1].ID != "zzz" {
		t.Errorf("first/last = %q/%q, want aaa/zzz", rows[0].ID, rows[len(rows)-1].ID)
	}
}

// TestRowsAndLookupDoNotShareCompat writes to the Compat of a row returned by
// Lookup and of a row returned by Rows, and checks the catalog still holds the
// original flags. Compat is a value type with no reference fields, so a copy is
// automatic; this test fails if a slice, map or pointer is ever added to it.
func TestRowsAndLookupDoNotShareCompat(t *testing.T) {
	const row = `
[[model]]
id = "with-compat"
context_window = 1000
max_output = 100
pricing = "unknown"
[model.compat]
no_parallel_tools = true
`
	want := Compat{NoParallelTools: true}

	t.Run("Lookup", func(t *testing.T) {
		c := mustLoad(t, row)
		got := c.Lookup("with-compat")
		if got.Compat != want {
			t.Fatalf("control: Lookup Compat = %+v, want %+v", got.Compat, want)
		}
		got.Compat = Compat{StrictTools: true, MaxTokensField: "max_completion_tokens"}
		if now := c.Lookup("with-compat").Compat; now != want {
			t.Errorf("after writing to a Lookup result, catalog Compat = %+v, want %+v", now, want)
		}
	})

	t.Run("Rows", func(t *testing.T) {
		c := mustLoad(t, row)
		rows := c.Rows()
		var found bool
		for i := range rows {
			if rows[i].ID != "with-compat" {
				continue
			}
			found = true
			if rows[i].Compat != want {
				t.Fatalf("control: Rows Compat = %+v, want %+v", rows[i].Compat, want)
			}
			rows[i].Compat = Compat{StrictTools: true}
		}
		if !found {
			t.Fatal("control: with-compat not in Rows()")
		}
		if now := c.Lookup("with-compat").Compat; now != want {
			t.Errorf("after writing to a Rows result, catalog Compat = %+v, want %+v", now, want)
		}
	})
}

// TestCompatUnknownKeyFailsAtLoad checks a key that is not a Compat field is an
// error naming the file and the key, whether it sits in a user file or would sit
// in the embedded snapshot.
func TestCompatUnknownKeyFailsAtLoad(t *testing.T) {
	p := writeUserFile(t, `
[[model]]
id = "m"
context_window = 1000
max_output = 100
pricing = "unknown"
[model.compat]
between_tools = true
no_such_flag = true
`)
	_, err := Load(p)
	if err == nil {
		t.Fatal("Load accepted an unknown compat key")
	}
	if !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "no_such_flag") {
		t.Errorf("error = %q, want it to name %s and no_such_flag", err, p)
	}
}

// TestCompatBadValueFailsAtLoad checks a wrongly typed flag and a bad
// max_tokens_field are both load errors, and the max_tokens_field message names
// the value.
func TestCompatBadValueFailsAtLoad(t *testing.T) {
	const head = `
[[model]]
id = "m"
context_window = 1000
max_output = 100
pricing = "unknown"
[model.compat]
`
	tests := []struct {
		name, body, wantIn string
	}{
		{"bogus max_tokens_field", `max_tokens_field = "bogus"`, `"bogus"`},
		{"max_tokens_field wrong case", `max_tokens_field = "Max_Tokens"`, `"Max_Tokens"`},
		{"flag given a string", `between_tools = "yes"`, "model.compat.between_tools"},
		{"max_tokens_field given a bool", `max_tokens_field = true`, "model.compat.max_tokens_field"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeUserFile(t, head+tc.body+"\n"))
			if err == nil {
				t.Fatal("Load accepted a bad compat value")
			}
			if !strings.Contains(err.Error(), tc.wantIn) {
				t.Errorf("error = %q, want it to contain %q", err, tc.wantIn)
			}
		})
	}
}

// TestCompatMaxTokensFieldAccepted checks the three legal spellings: absent,
// "max_tokens" and "max_completion_tokens".
func TestCompatMaxTokensFieldAccepted(t *testing.T) {
	for _, v := range []string{"", "max_tokens", "max_completion_tokens"} {
		c := mustLoad(t, "[[model]]\nid = \"m\"\ncontext_window = 1000\nmax_output = 100\npricing = \"unknown\"\n[model.compat]\nmax_tokens_field = \""+v+"\"\n")
		if got := c.Lookup("m").Compat.MaxTokensField; got != v {
			t.Errorf("MaxTokensField = %q, want %q", got, v)
		}
	}
}

// TestEmbeddedBetweenToolsRows pins which embedded rows opt in to between_tools:
// exactly the three ids below, and no other embedded row. The ids are written
// out so that a new row cannot join the list by accident.
func TestEmbeddedBetweenToolsRows(t *testing.T) {
	want := map[string]bool{
		"claude-sonnet-5-5": true,
		"claude-opus-5-5":   true,
		"claude-fable-5-1":  true,
	}
	for _, r := range Embedded().Rows() {
		if got := r.Compat.BetweenTools; got != want[r.ID] {
			t.Errorf("%s: BetweenTools = %v, want %v", r.ID, got, want[r.ID])
		}
		// No other flag is set on any embedded row.
		other := r.Compat
		other.BetweenTools = false
		if other != (Compat{}) {
			t.Errorf("%s: Compat = %+v, want only BetweenTools possibly set", r.ID, r.Compat)
		}
	}
}

// TestUserRowWithoutCompatDropsBetweenTools checks a user row replaces the whole
// embedded row, compat included: a user row for claude-sonnet-5-5 with no
// [model.compat] has BetweenTools false, and one that repeats the flag keeps it.
func TestUserRowWithoutCompatDropsBetweenTools(t *testing.T) {
	const row = `
[[model]]
id = "claude-sonnet-5-5"
context_window = 1000000
max_output = 128000
pricing = "unknown"
`
	if !Embedded().Lookup("claude-sonnet-5-5").Compat.BetweenTools {
		t.Fatal("control: the embedded claude-sonnet-5-5 row has no BetweenTools")
	}
	if mustLoad(t, row).Lookup("claude-sonnet-5-5").Compat.BetweenTools {
		t.Error("user row without compat: BetweenTools = true, want false")
	}
	if !mustLoad(t, row+"[model.compat]\nbetween_tools = true\n").Lookup("claude-sonnet-5-5").Compat.BetweenTools {
		t.Error("user row repeating the flag: BetweenTools = false, want true")
	}
}

// TestRateFieldsCoverEveryRawRate fails when a *float64 field is added to
// rawRow without an entry in rateFields, which would leave it unchecked.
func TestRateFieldsCoverEveryRawRate(t *testing.T) {
	listed := map[string]bool{}
	for _, rf := range rateFields {
		listed[rf.key] = true
	}
	rt := reflect.TypeOf(rawRow{})
	var floats int
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if f.Type != reflect.TypeOf((*float64)(nil)) {
			continue
		}
		floats++
		if tag := f.Tag.Get("toml"); !listed[tag] {
			t.Errorf("rawRow field %s (toml %q) is not in rateFields", f.Name, tag)
		}
	}
	if floats != len(rateFields) {
		t.Errorf("rawRow has %d *float64 fields, rateFields lists %d", floats, len(rateFields))
	}
}
