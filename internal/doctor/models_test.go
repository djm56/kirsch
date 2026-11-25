package doctor

import (
	"path/filepath"
	"strings"
	"testing"
)

const modelsGlobal = `
[provider]
default = "opencode"

[provider.second]
base_url = "https://second.example/v1"
auth = "bearer"
api_key_env = "SECOND_KEY"
model = "second-model"
`

// TestDoctorUsesModelsMain: with [models].main naming another endpoint, the key
// and model lines name that endpoint, and the config check carries the warn that
// [models].main overrides provider.default. The same run without [models] is the
// control: it names the default endpoint and has no such warn.
func TestDoctorUsesModelsMain(t *testing.T) {
	chdirOutsideRepo(t)
	dir := t.TempDir()
	run := func(extra string) Outcome {
		p := filepath.Join(dir, "config.toml")
		writeFile(t, p, modelsGlobal+extra)
		return Run(Options{LookPath: lookWithout(), GlobalConfigPath: p, ModelsPath: filepath.Join(dir, "none.toml")})
	}
	const overridesText = `[models].main = "second" and [provider].default = "opencode" name different endpoints; [models].main is used`
	hasOverride := func(o Outcome) *Result {
		for _, r := range find(o.Results, "config") {
			if strings.Contains(r.Detail, overridesText) {
				return &r
			}
		}
		return nil
	}

	ctl := run("")
	if k := one(t, ctl.Results, "key"); !strings.HasPrefix(k.Detail, "endpoint opencode:") {
		t.Errorf("control key line = %q, want the default endpoint", k.Detail)
	}
	if hasOverride(ctl) != nil {
		t.Error("control: override warn present without [models]")
	}

	o := run("\n[models]\nmain = \"second\"\n")
	if k := one(t, o.Results, "key"); !strings.HasPrefix(k.Detail, "endpoint second:") {
		t.Errorf("key line = %q, want the [models].main endpoint", k.Detail)
	}
	if m := one(t, o.Results, "model"); !strings.HasPrefix(m.Detail, "endpoint second, model second-model:") {
		t.Errorf("model line = %q, want the [models].main endpoint's model", m.Detail)
	}
	r := hasOverride(o)
	if r == nil {
		t.Fatalf("no override warn among the config results: %v", find(o.Results, "config"))
	}
	if r.Status != StatusWarn {
		t.Errorf("override result status = %v, want warn", r.Status)
	}
}
