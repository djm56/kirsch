package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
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
	wantKeys := []string{"context_window", "discovered", "endpoint", "known", "max_output", "model", "pricing", "roles", "unverified"}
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

// discoverConfig is an openai-chat endpoint "lm" with discover = true at baseURL.
func discoverConfig(baseURL, auth string) string {
	s := "[provider.lm]\napi = \"openai-chat\"\nbase_url = \"" + baseURL + "\"\nauth = \"" + auth + "\"\n"
	if auth == "bearer" {
		s += "api_key_env = \"LM_TEST_KEY\"\n"
	}
	return s + "model = \"qwen/qwen3.5-9b\"\ndiscover = true\n"
}

// lmStudioServer serves the recorded LM Studio /v1/models body and records the
// Authorization header of the last request ("-" when absent).
func lmStudioServer(t *testing.T) (*httptest.Server, *atomic.Value) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "probe", "lmstudio", "2026-12-22T0913Z", "_global", "C0-models.sse"))
	if err != nil {
		t.Fatal(err)
	}
	var auth atomic.Value
	auth.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if h := r.Header.Get("Authorization"); h != "" {
			auth.Store(h)
		} else {
			auth.Store("-")
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &auth
}

// TestModelsDiscoveredRowsTable: an openai-chat discover endpoint on a loopback
// httptest server lists its configured row and then the other discovered id,
// marked "(discovered)" in ROLES, flat-priced (loopback, O34) and not in the
// catalog. The configured row keeps Lookup's figures (unknown pricing), the
// embedded-catalog rows around it are unchanged, nothing reaches
// stderr, and no Authorization header is sent for auth = "none".
func TestModelsDiscoveredRowsTable(t *testing.T) {
	cfgHome := isolatedEnv(t)
	srv, auth := lmStudioServer(t)
	writeUserConfig(t, cfgHome, discoverConfig(srv.URL+"/v1", "none"))
	stdout, stderr, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if got := auth.Load(); got != "-" {
		t.Errorf("Authorization = %q, want none sent", got)
	}
	fb := model.Embedded().Lookup("qwen/qwen3.5-9b")
	w, o := strconv.Itoa(fb.ContextWindow), strconv.Itoa(fb.MaxOutput)
	want := [][]string{
		{"ENDPOINT", "MODEL", "WINDOW", "MAX OUTPUT", "PRICING", "ROLES"},
		{"anthropic", "claude-sonnet-5-5", "1000000", "128000", "per_token", "-"},
		{"lm", "qwen/qwen3.5-9b", w, o, "unknown (not in catalog)", "-"},
		{"lm", "text-embedding-nomic-embed-text-v1.5", w, o, "flat (not in catalog)", "(discovered)"},
		{"opencode", "minimax-m3", "512000", "131072", "per_token", "main, compact, quick"},
	}
	if got := tableCells(stdout); !reflect.DeepEqual(got, want) {
		t.Errorf("table cells = %q, want %q", got, want)
	}
}

// TestModelsDiscoveredRowsJSON: the same setup with --json gives the discovered
// row with discovered true, empty roles and flat pricing, and the configured row
// with discovered false.
func TestModelsDiscoveredRowsJSON(t *testing.T) {
	cfgHome := isolatedEnv(t)
	srv, _ := lmStudioServer(t)
	writeUserConfig(t, cfgHome, discoverConfig(srv.URL+"/v1", "none"))
	stdout, _, err := modelsRun(t, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got []modelRow
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	fb := model.Embedded().Lookup("qwen/qwen3.5-9b")
	want := []modelRow{
		{Endpoint: "lm", Model: "qwen/qwen3.5-9b", ContextWindow: fb.ContextWindow, MaxOutput: fb.MaxOutput, Pricing: "unknown", Roles: []string{}},
		{Endpoint: "lm", Model: "text-embedding-nomic-embed-text-v1.5", ContextWindow: fb.ContextWindow, MaxOutput: fb.MaxOutput, Pricing: "flat", Roles: []string{}, Discovered: true},
	}
	var lm []modelRow
	for _, r := range got {
		if r.Endpoint == "lm" {
			lm = append(lm, r)
		}
	}
	if !reflect.DeepEqual(lm, want) {
		t.Errorf("lm rows = %+v, want %+v", lm, want)
	}
	if !strings.Contains(stdout, "\"discovered\": true") || !strings.Contains(stdout, "\"discovered\": false") {
		t.Errorf("stdout lacks the discovered field for both kinds of row: %q", stdout)
	}
}

// TestModelsDiscoverBearerKey: with auth = "bearer" and the key variable set,
// the request carries it, and the key never reaches stdout or stderr.
func TestModelsDiscoverBearerKey(t *testing.T) {
	cfgHome := isolatedEnv(t)
	srv, auth := lmStudioServer(t)
	writeUserConfig(t, cfgHome, discoverConfig(srv.URL+"/v1", "bearer"))
	setEnv(t, "LM_TEST_KEY", "sk-lm-secret")
	stdout, stderr, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := auth.Load(); got != "Bearer sk-lm-secret" {
		t.Errorf("Authorization = %q", got)
	}
	if !strings.Contains(stdout, "text-embedding-nomic-embed-text-v1.5") {
		t.Errorf("no discovered row: %q", stdout)
	}
	if strings.Contains(stdout+stderr, "sk-lm-secret") {
		t.Error("the key reached output")
	}
}

// TestModelsDiscoverNoKeySkipped: a bearer endpoint with no key set is not
// asked: one stderr line names it, the configured row prints, exit 0.
func TestModelsDiscoverNoKeySkipped(t *testing.T) {
	cfgHome := isolatedEnv(t)
	srv, auth := lmStudioServer(t)
	writeUserConfig(t, cfgHome, discoverConfig(srv.URL+"/v1", "bearer"))
	setEnv(t, "LM_TEST_KEY", "")
	setEnv(t, "KIRSCH_LM_TEST_KEY", "")
	stdout, stderr, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := auth.Load(); got != "" {
		t.Errorf("a request was made: %q", got)
	}
	want := "kirsch: models: endpoint \"lm\": discovery skipped: no API key (set KIRSCH_LM_TEST_KEY or LM_TEST_KEY)\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if !strings.Contains(stdout, "qwen/qwen3.5-9b") || strings.Contains(stdout, "(discovered)") {
		t.Errorf("stdout = %q, want the configured row only", stdout)
	}
}

// TestModelsDiscoverFailureKeepsConfiguredRows: a server that answers 500 gives
// one stderr line naming the endpoint and the status, the configured rows still
// print, and the command succeeds.
func TestModelsDiscoverFailureKeepsConfiguredRows(t *testing.T) {
	cfgHome := isolatedEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	writeUserConfig(t, cfgHome, discoverConfig(srv.URL+"/v1", "none"))
	stdout, stderr, err := modelsRun(t)
	if err != nil {
		t.Fatalf("discovery failure failed the command: %v", err)
	}
	if want := "kirsch: models: endpoint \"lm\": discovery failed: HTTP 500\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if !strings.Contains(stdout, "qwen/qwen3.5-9b") || strings.Contains(stdout, "(discovered)") {
		t.Errorf("stdout = %q, want the configured rows only", stdout)
	}
}

// hostileIDs are model ids a hostile server could send: an OSC 52 clipboard
// write, a newline that would fake a table row, and a tab that would shift
// columns.
var hostileIDs = []string{
	"evil\x1b]52;c;QUFB\x07",
	"row\nFAKE\t1\t2\tflat\t(discovered)",
	"tab\tid",
}

// hostileServer answers /v1/models with hostileIDs, encoded as valid JSON.
func hostileServer(t *testing.T) *httptest.Server {
	t.Helper()
	type entry struct {
		ID string `json:"id"`
	}
	var data []entry
	for _, id := range hostileIDs {
		data = append(data, entry{ID: id})
	}
	body, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestModelsHostileIDsAreSkipped: discovered ids holding ESC, a newline or a tab
// (hostileIDs) are not listed, so no control byte reaches the table and the
// output is the header and the three configured rows. The one stderr line says
// how many were skipped and why, and holds no id.
func TestModelsHostileIDsAreSkipped(t *testing.T) {
	cfgHome := isolatedEnv(t)
	srv := hostileServer(t)
	writeUserConfig(t, cfgHome, discoverConfig(srv.URL+"/v1", "none"))
	stdout, stderr, err := modelsRun(t)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(stdout, '\x1b') || strings.ContainsRune(stdout, '\x07') || strings.ContainsRune(stdout, '\t') {
		t.Errorf("stdout holds a raw control character: %q", stdout)
	}
	if strings.Contains(stdout, "(discovered)") || strings.Contains(stdout, "FAKE") {
		t.Errorf("stdout lists a hostile id: %q", stdout)
	}
	if n := strings.Count(stdout, "\n"); n != 4 {
		t.Errorf("stdout has %d lines, want 4 (header and three configured rows): %q", n, stdout)
	}
	want := "kirsch: models: endpoint \"lm\": skipped 3 model ids: " + model.SkippedIDsReason + "\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

// TestModelsListsTheIDsThePickerOffers: `kirsch models` and the /model picker
// apply one rule (model.FilterDiscoveredIDs). A server sending two good ids, one
// with a space and one over the length limit gets the two good ids listed (the
// control) and one stderr line counting the two skipped; --json lists the same
// two and stays valid.
func TestModelsListsTheIDsThePickerOffers(t *testing.T) {
	ids := []string{"good-one", "two words", strings.Repeat("z", model.MaxDiscoveredIDBytes+1), "good-two"}
	body, err := json.Marshal(map[string]any{"data": func() []map[string]string {
		var d []map[string]string
		for _, id := range ids {
			d = append(d, map[string]string{"id": id})
		}
		return d
	}()})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	cfgHome := isolatedEnv(t)
	writeUserConfig(t, cfgHome, discoverConfig(srv.URL+"/v1", "none"))

	stdout, stderr, err := modelsRun(t, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(stdout)) {
		t.Fatalf("stdout is not valid JSON: %q", stdout)
	}
	var rows []modelRow
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		if r.Discovered {
			got = append(got, r.Model)
		}
	}
	if want := []string{"good-one", "good-two"}; !reflect.DeepEqual(got, want) {
		t.Errorf("discovered ids = %q, want %q", got, want)
	}
	want := "kirsch: models: endpoint \"lm\": skipped 2 model ids: " + model.SkippedIDsReason + "\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

// TestSkippedIDsLine: the stderr line for skipped ids names the endpoint (quoted),
// the count and the fixed reason, on one line.
func TestSkippedIDsLine(t *testing.T) {
	want := "kirsch: models: endpoint \"lm\": skipped 2 model ids: too long or containing spaces or control characters\n"
	if got := skippedIDsLine("lm", 2); got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
	if got := skippedIDsLine("a\x1b[2Jb", 1); strings.ContainsRune(got, '\x1b') || strings.Count(got, "\n") != 1 {
		t.Errorf("line with a hostile endpoint name = %q, want it quoted on one line", got)
	}
}

// TestDiscoveryFailedLineQuotesControlCharacters: error text with an escape
// sequence reaches the stderr line quoted; plain text is left as it is.
func TestDiscoveryFailedLineQuotesControlCharacters(t *testing.T) {
	got := discoveryFailedLine("lm", errors.New("bad\x1b[2Jtext\n"))
	if strings.ContainsRune(got, '\x1b') || strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") {
		t.Errorf("line holds a raw control character: %q", got)
	}
	want := "kirsch: models: endpoint \"lm\": discovery failed: " + strconv.Quote("bad\x1b[2Jtext\n") + "\n"
	if got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
	if got := discoveryFailedLine("lm", errors.New("HTTP 500")); got != "kirsch: models: endpoint \"lm\": discovery failed: HTTP 500\n" {
		t.Errorf("plain line = %q", got)
	}
}

// TestModelRowsDiscoveredPricingByBaseURL: modelRows prices a discovered id the
// catalog lacks as unknown on a remote https base_url and flat on loopback (O34),
// and returns the catalog row (Known, its own pricing) for a discovered id the
// catalog holds, on either. The configured model is not repeated.
func TestModelRowsDiscoveredPricingByBaseURL(t *testing.T) {
	found := map[string][]string{"opencode": {"minimax-m3", "claude-sonnet-5-5", "mystery-model"}}
	for _, tc := range []struct {
		name, baseURL, wantPricing string
	}{
		{"remote", "https://example.invalid/v1", "unknown"},
		{"loopback", "http://127.0.0.1:1/v1", "flat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Defaults()
			ep := cfg.Provider.Endpoints["opencode"]
			ep.BaseURL = tc.baseURL
			cfg.Provider.Endpoints["opencode"] = ep
			rows, err := modelRows(cfg, model.Embedded(), found)
			if err != nil {
				t.Fatal(err)
			}
			var disc []modelRow
			for _, r := range rows {
				if r.Discovered {
					disc = append(disc, r)
				}
			}
			if len(disc) != 2 {
				t.Fatalf("discovered rows = %+v, want 2", disc)
			}
			known, mystery := disc[0], disc[1]
			if known.Model != "claude-sonnet-5-5" || !known.Known || known.Pricing != "per_token" || known.ContextWindow != 1000000 {
				t.Errorf("catalog-known discovered row = %+v", known)
			}
			if mystery.Model != "mystery-model" || mystery.Known || mystery.Pricing != tc.wantPricing {
				t.Errorf("unknown discovered row = %+v, want pricing %q", mystery, tc.wantPricing)
			}
		})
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
