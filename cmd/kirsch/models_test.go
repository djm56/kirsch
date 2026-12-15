package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
)

// These tests call isolatedEnv first, which isolates the environment as
// isolatedEnv describes.

// modelsRun calls run() with "models" ahead of args, so the subcommand
// dispatch, the --json guard and runModels are on the path, and returns stdout,
// stderr and the error from run.
func modelsRun(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := run(append([]string{"models"}, args...), &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

// writeUserModels writes body as models.toml next to the global config.
func writeUserModels(t *testing.T, cfgHome, body string) {
	t.Helper()
	path := filepath.Join(cfgHome, "kirsch", "models.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// columnGap splits a table line on runs of two or more spaces. Cell text holds
// single spaces only, so the split recovers the cells.
var columnGap = regexp.MustCompile(` {2,}`)

// tableCells returns the cells of each line of out.
func tableCells(out string) [][]string {
	var rows [][]string
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		rows = append(rows, columnGap.Split(strings.TrimRight(l, " "), -1))
	}
	return rows
}

// TestModelsDefaultConfigText runs `models` with no config files and asserts the
// header and the exact cells of the rows, in endpoint-name order. The opencode
// row, which is the default main endpoint, carries main, compact and quick
// because compact and quick are unset; the anthropic row has no role and shows
// "-". Neither default model's catalog row is marked unverified, so no PRICING
// cell carries the suffix; TestPricingTextMarksUnverifiedRows covers the suffix.
func TestModelsDefaultConfigText(t *testing.T) {
	isolatedEnv(t)
	stdout, stderr, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	want := [][]string{
		{"ENDPOINT", "MODEL", "WINDOW", "MAX OUTPUT", "PRICING", "ROLES"},
		{"anthropic", "claude-sonnet-5-5", "1000000", "128000", "per_token", "-"},
		{"opencode", "minimax-m3", "512000", "131072", "per_token", "main, compact, quick"},
	}
	if got := tableCells(stdout); !reflect.DeepEqual(got, want) {
		t.Errorf("table cells = %q, want %q", got, want)
	}
}

// TestPricingTextMarksUnverifiedRows: a known row marked unverified gets the
// "(unverified)" suffix, a verified one does not, and an unknown model says it
// is not in the catalog. The embedded minimax-m3.1-flash row is the unverified
// case, so the test also fails if that row loses its mark.
func TestPricingTextMarksUnverifiedRows(t *testing.T) {
	flash := model.Embedded().Lookup("minimax-m3.1-flash")
	cases := []struct {
		name string
		row  modelRow
		want string
	}{
		{"unverified", modelRow{Known: true, Pricing: "per_token", Unverified: flash.Unverified}, "per_token (unverified)"},
		{"verified", modelRow{Known: true, Pricing: "per_token"}, "per_token"},
		{"unknown", modelRow{Pricing: "unknown"}, "unknown (not in catalog)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pricingText(tc.row); got != tc.want {
				t.Errorf("pricingText = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestModelsRolesFollowConfig sets [models] main = anthropic, compact = opencode
// and fallback = [opencode], and asserts each role lands on its endpoint: quick
// is unset so it follows main, and the fallback entry shows its position.
func TestModelsRolesFollowConfig(t *testing.T) {
	cfgHome := isolatedEnv(t)
	writeUserConfig(t, cfgHome, "[models]\nmain = \"anthropic\"\ncompact = \"opencode\"\nfallback = [\"opencode\"]\n")
	stdout, _, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	got := tableCells(stdout)
	if len(got) != 3 {
		t.Fatalf("got %d lines, want a header and two rows: %q", len(got), got)
	}
	if want := []string{"anthropic", "claude-sonnet-5-5", "1000000", "128000", "per_token", "main, quick"}; !reflect.DeepEqual(got[1], want) {
		t.Errorf("anthropic row = %q, want %q", got[1], want)
	}
	if want := []string{"opencode", "minimax-m3", "512000", "131072", "per_token", "compact, fallback 1"}; !reflect.DeepEqual(got[2], want) {
		t.Errorf("opencode row = %q, want %q", got[2], want)
	}
}

// TestModelsUserCatalogOverridesWindow lays a models.toml row over the
// anthropic model's id and asserts the WINDOW and MAX OUTPUT cells show it.
func TestModelsUserCatalogOverridesWindow(t *testing.T) {
	cfgHome := isolatedEnv(t)
	writeUserModels(t, cfgHome, `[[model]]
id = "claude-sonnet-5-5"
context_window = 555000
max_output = 7000
pricing = "per_token"
input_per_mtok = 1.0
output_per_mtok = 2.0
cache_read_per_mtok = 0.1
cache_write_per_mtok = 1.0
`)
	stdout, _, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	got := tableCells(stdout)
	if want := []string{"anthropic", "claude-sonnet-5-5", "555000", "7000", "per_token", "-"}; len(got) != 3 || !reflect.DeepEqual(got[1], want) {
		t.Errorf("table cells = %q, want the anthropic row %q", got, want)
	}
}

// customEndpointConfig adds an endpoint "custom" whose model id is in no catalog
// row.
const customEndpointConfig = `[provider.custom]
base_url = "https://example.test/v1"
auth = "bearer"
api_key_env = "CUSTOM_KEY"
model = "mystery-model"
`

// TestModelsModelNotInCatalog configures an endpoint whose model has no catalog
// row and asserts the PRICING cell says so and the window and output limit are
// the figures Lookup returns for an unknown id.
func TestModelsModelNotInCatalog(t *testing.T) {
	cfgHome := isolatedEnv(t)
	writeUserConfig(t, cfgHome, customEndpointConfig)
	stdout, _, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	fallback := model.Embedded().Lookup("mystery-model")
	var row []string
	for _, r := range tableCells(stdout) {
		if r[0] == "custom" {
			row = r
		}
	}
	want := []string{"custom", "mystery-model", strconv.Itoa(fallback.ContextWindow), strconv.Itoa(fallback.MaxOutput), "unknown (not in catalog)", "-"}
	if !reflect.DeepEqual(row, want) {
		t.Errorf("custom row = %q, want %q", row, want)
	}
}

// TestModelsJSON runs `models --json` with [models] set and an endpoint outside
// the catalog, unmarshals stdout, and compares it with the expected rows. The
// output ends in a newline and is indented two spaces. Each object's keys are
// also decoded into a map and compared with a literal list, so a renamed JSON
// tag fails here even though the round trip through modelRow would not.
func TestModelsJSON(t *testing.T) {
	cfgHome := isolatedEnv(t)
	writeUserConfig(t, cfgHome, customEndpointConfig+"[models]\nmain = \"anthropic\"\nfallback = [\"opencode\"]\n")
	stdout, _, err := modelsRun(t, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(stdout, "]\n") || !strings.HasPrefix(stdout, "[\n  {\n    \"endpoint\"") {
		t.Errorf("stdout is not a newline-ended array indented by two spaces: %q", stdout)
	}
	var got []modelRow
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	unknown := model.Embedded().Lookup("mystery-model")
	want := []modelRow{
		{
			Endpoint: "anthropic", Model: "claude-sonnet-5-5", Known: true, ContextWindow: 1000000, MaxOutput: 128000,
			Pricing: "per_token", Roles: []string{"main", "compact", "quick"},
		},
		{
			Endpoint: "custom", Model: "mystery-model", Known: false, ContextWindow: unknown.ContextWindow, MaxOutput: unknown.MaxOutput,
			Pricing: "unknown", Roles: []string{},
		},
		{
			Endpoint: "opencode", Model: "minimax-m3", Known: true, ContextWindow: 512000, MaxOutput: 131072,
			Pricing: "per_token", Roles: []string{"fallback 1"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %+v, want %+v", got, want)
	}

	var objects []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &objects); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"context_window", "endpoint", "known", "max_output", "model", "pricing", "roles", "unverified"}
	if len(objects) != len(want) {
		t.Fatalf("got %d objects, want %d", len(objects), len(want))
	}
	for i, obj := range objects {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(keys, wantKeys) {
			t.Errorf("object %d keys = %q, want %q", i, keys, wantKeys)
		}
	}
}

// TestModelsJSONGuard runs --json with doctor, with resume and with no
// subcommand and asserts the error text and that nothing reaches stdout.
// Control: the same flag with `models` prints, so an empty stdout comes from
// the guard. run is called directly because the guard sits in run, ahead of
// every subcommand.
func TestModelsJSONGuard(t *testing.T) {
	isolatedEnv(t)
	t.Chdir(t.TempDir())
	const want = "--json is only valid with `kirsch models`"
	for _, args := range [][]string{{"doctor", "--json"}, {"resume", "--json"}, {"--json"}} {
		var stdout, stderr bytes.Buffer
		err := run(args, &stdout, &stderr)
		if err == nil || err.Error() != want {
			t.Errorf("run(%q) error = %v, want %q", args, err, want)
		}
		if stdout.Len() != 0 {
			t.Errorf("run(%q) wrote to stdout: %q", args, stdout.String())
		}
	}
	if out, _, err := modelsRun(t, "--json"); err != nil || out == "" {
		t.Errorf("control: models --json = %q, %v; want output and no error", out, err)
	}
}

// TestModelsOutsideRepository runs `models` from a temp directory that is not a
// git repository, with no --workspace, and asserts it succeeds and prints rows.
func TestModelsOutsideRepository(t *testing.T) {
	isolatedEnv(t)
	t.Chdir(t.TempDir())
	stdout, _, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "opencode") {
		t.Errorf("stdout has no opencode row: %q", stdout)
	}
}

// TestModelsErrorsMatchStart gives a config naming an unknown endpoint in
// [models], and a malformed models.toml, and asserts run returns the error text
// that the load, Validate and catalog calls `kirsch` makes at start return for
// the same files, with nothing on stdout. Those expected texts are computed by
// calling config.Load, Validate and model.Load on the same paths.
func TestModelsErrorsMatchStart(t *testing.T) {
	t.Run("unknown endpoint in [models]", func(t *testing.T) {
		cfgHome := isolatedEnv(t)
		writeUserConfig(t, cfgHome, "[models]\ncompact = \"nowhere\"\n")
		cfg, _, err := config.Load(config.Options{GlobalPath: filepath.Join(cfgHome, "kirsch", "config.toml")})
		if err != nil {
			t.Fatal(err)
		}
		want := cfg.Validate()
		if want == nil {
			t.Fatal("control: Validate accepted the config")
		}
		stdout, _, err := modelsRun(t)
		if err == nil || err.Error() != want.Error() {
			t.Errorf("error = %v, want %v", err, want)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})
	t.Run("bad models.toml", func(t *testing.T) {
		cfgHome := isolatedEnv(t)
		writeUserModels(t, cfgHome, "this is not toml\n")
		_, want := model.Load(filepath.Join(cfgHome, "kirsch", "models.toml"))
		if want == nil {
			t.Fatal("control: model.Load accepted the file")
		}
		stdout, _, err := modelsRun(t)
		if err == nil || err.Error() != want.Error() {
			t.Errorf("error = %v, want %v", err, want)
		}
		if stdout != "" {
			t.Errorf("stdout = %q, want empty", stdout)
		}
	})
}
