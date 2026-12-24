package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// quotaEndpoint is a global-file body whose endpoint "mine" carries the given
// [[provider.mine.quota]] text.
func quotaEndpoint(quota string) string {
	return mineEndpoint("x-api-key", "") + quota
}

// TestQuotaLoads: a list of quotas decodes in file order, one endpoint can hold a
// 5-hour and a weekly cap together, and an endpoint with none has an empty list.
func TestQuotaLoads(t *testing.T) {
	cfg, err := loadAndValidate(t, quotaEndpoint(`
[[provider.mine.quota]]
window = "5h"
unit = "requests"
limit = 200

[[provider.mine.quota]]
window = "7d"
unit = "tokens"
limit = 5000000

[[provider.mine.quota]]
window = "month"
unit = "requests"
limit = 1000
`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want := []Quota{
		{Window: "5h", Unit: "requests", Limit: 200},
		{Window: "7d", Unit: "tokens", Limit: 5000000},
		{Window: "month", Unit: "requests", Limit: 1000},
	}
	got := cfg.Provider.QuotasFor("mine")
	if len(got) != len(want) {
		t.Fatalf("quota = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("quota[%d] = %v, want %v", i, got[i], want[i])
		}
	}

	plain, err := loadAndValidate(t, mineEndpoint("x-api-key", ""))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if n := len(plain.Provider.QuotasFor("mine")); n != 0 {
		t.Errorf("an endpoint with no quota has %d entries", n)
	}
}

// TestQuotaRefusals: each bad quota fails the load with a message that names the
// key.
func TestQuotaRefusals(t *testing.T) {
	entry := func(window, unit, limit string) string {
		return "\n[[provider.mine.quota]]\nwindow = " + window + "\nunit = " + unit + "\nlimit = " + limit + "\n"
	}
	tests := []struct {
		name, body, want string
	}{
		{"unknown window", entry(`"1h"`, `"tokens"`, "10"), `quota[0].window = "1h"`},
		{"unknown unit", entry(`"5h"`, `"dollars"`, "10"), `quota[0].unit = "dollars"`},
		{"zero limit", entry(`"5h"`, `"tokens"`, "0"), "quota[0].limit = 0"},
		{"negative limit", entry(`"5h"`, `"tokens"`, "-3"), "quota[0].limit = -3"},
		{"limit is a string", entry(`"5h"`, `"tokens"`, `"10"`), "limit must be a whole number"},
		{"limit is a float", entry(`"5h"`, `"tokens"`, "1.5"), "limit must be a whole number"},
		{"missing window", "\n[[provider.mine.quota]]\nunit = \"tokens\"\nlimit = 1\n", `window = ""`},
		{"missing limit", "\n[[provider.mine.quota]]\nwindow = \"5h\"\nunit = \"tokens\"\n", "limit = 0"},
		{"unknown key", entry(`"5h"`, `"tokens"`, "10") + "extra = 1\n", "extra is not a quota key"},
		{"same window and unit twice", entry(`"7d"`, `"tokens"`, "10") + entry(`"7d"`, `"tokens"`, "20"), "set twice"},
		{"quota is a table, not an array", "\n[provider.mine.quota]\nwindow = \"5h\"\n", "array of tables"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadAndValidate(t, quotaEndpoint(tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "provider.mine.quota") {
				t.Errorf("err = %v does not name provider.mine.quota", err)
			}
		})
	}
}

// TestQuotaSameWindowDifferentUnitIsFine: a window may appear once per unit.
func TestQuotaSameWindowDifferentUnitIsFine(t *testing.T) {
	_, err := loadAndValidate(t, quotaEndpoint(`
[[provider.mine.quota]]
window = "7d"
unit = "tokens"
limit = 10

[[provider.mine.quota]]
window = "7d"
unit = "requests"
limit = 10
`))
	if err != nil {
		t.Fatalf("err = %v", err)
	}
}

// TestQuotaValidateHandBuilt: Validate holds a hand-built Config to the same rules.
func TestQuotaValidateHandBuilt(t *testing.T) {
	cfg := Defaults()
	cfg.Provider.Quotas = map[string][]Quota{cfg.Provider.Default: {{Window: "5h", Unit: "tokens", Limit: 0}}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "limit = 0") {
		t.Fatalf("Validate = %v, want a limit error", err)
	}
}

// TestQuotaProjectFileIgnored: a project file may not set a quota. It is a
// per-account setting, and a repository has no say in it (it changes nothing a
// request does, but it would let a repository put a false gauge in the status
// bar). The key is ignored with a warning and the global quota stands.
func TestQuotaProjectFileIgnored(t *testing.T) {
	dir := t.TempDir()
	g := write(t, dir, "g.toml", quotaEndpoint(`
[[provider.mine.quota]]
window = "5h"
unit = "requests"
limit = 200
`))
	projDir := filepath.Join(dir, "ws", ".kirsch")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := write(t, projDir, "config.toml", `
[[provider.mine.quota]]
window = "7d"
unit = "tokens"
limit = 1
`)
	cfg, warns, err := Load(Options{GlobalPath: g, ProjectPath: p})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	got := cfg.Provider.QuotasFor("mine")
	if len(got) != 1 || got[0].Window != "5h" {
		t.Fatalf("quota = %v, want the global 5h entry only", got)
	}
	found := false
	for _, w := range warns {
		if w.Kind == WarnProjectIgnored && strings.HasPrefix(w.Key, "provider.mine.quota") {
			found = true
		}
	}
	if !found {
		t.Errorf("no project-ignored warning for provider.mine.quota in %v", warns)
	}
}
