package doctor

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/djm56/kirsch/internal/config"
)

// offlineLine runs doctor over a global config file holding body, with the
// --offline flag as given, and returns the offline line. The working directory is
// outside any repository so no project file is read.
func offlineLine(t *testing.T, body string, flag bool) Result {
	t.Helper()
	chdirOutsideRepo(t)
	path := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, path, body)
	out := Run(Options{LookPath: lookWithout(), GlobalConfigPath: path, Offline: flag})
	if !out.ConfigLoaded {
		t.Fatalf("control: the config did not load: %+v", find(out.Results, "config"))
	}
	return one(t, out.Results, "offline")
}

// builtinRefused returns the names of the built-in endpoints, sorted: all remote,
// so with offline on each is listed as refused whatever the config adds. extra is
// merged in and the result re-sorted.
func builtinRefused(extra ...string) string {
	var names []string
	for name := range config.Defaults().Provider.Endpoints {
		names = append(names, name)
	}
	names = append(names, extra...)
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// locFarConfig defines a loopback endpoint "loc" and a remote one "far", then
// makes loc the default. tail is appended after the [provider] tables.
func locFarConfig(providerKeys, tail string) string {
	return "[provider]\ndefault = \"loc\"\n" + providerKeys +
		"[provider.loc]\nbase_url = \"http://127.0.0.1:11434/v1\"\napi = \"openai-chat\"\nauth = \"none\"\nmodel = \"m\"\n" +
		"[provider.far]\nbase_url = \"https://far.example/v1\"\nauth = \"bearer\"\napi_key_env = \"FAR_KEY\"\nmodel = \"m\"\n" +
		tail
}

// TestOfflineLineOff: entry point Run. With neither the flag nor the setting the
// line is ok and says "off".
func TestOfflineLineOff(t *testing.T) {
	got := offlineLine(t, locFarConfig("", ""), false)
	if got.Status != StatusOK || got.Detail != "off" {
		t.Errorf("offline line = %+v, want {ok off}", got)
	}
}

// TestOfflineLineOnAllLoopback: entry point Run. With offline on and every role on
// a loopback endpoint, the line is ok and lists the loopback endpoint as allowed
// and the rest (the built-ins and "far", which no role names) as refused, each in
// name order. Both ways of turning it on give the same line.
func TestOfflineLineOnAllLoopback(t *testing.T) {
	want := "on; allowed: loc; refused: " + builtinRefused("far")
	for _, tc := range []struct {
		name string
		keys string
		flag bool
	}{
		{"setting", "offline = true\n", false},
		{"flag", "", true},
		{"both", "offline = true\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := offlineLine(t, locFarConfig(tc.keys, ""), tc.flag)
			if got.Status != StatusOK || got.Detail != want {
				t.Errorf("offline line = %+v, want {ok %q}", got, want)
			}
		})
	}
}

// TestOfflineLineEmptyList: entry point Run. An empty list reads "none". The
// built-in endpoints are all remote, so a config with no loopback endpoint of its
// own has an empty allowed list.
func TestOfflineLineEmptyList(t *testing.T) {
	got := offlineLine(t, "", true)
	if !strings.Contains(got.Detail, "allowed: none; refused: ") {
		t.Errorf("offline line = %+v, want it to read allowed: none", got)
	}
}

// TestOfflineLineRefusedRoleFails: entry point Run. With offline on, a compact,
// quick or fallback role that names a refused endpoint makes the line a fail that
// names the setting and the endpoint, because kirsch would refuse to start whatever
// --model says. The first setting in config.OfflineSettings order is the one
// named, and a refused configured main alongside does not hide it (a fail wins over
// the warn). With offline off the same config is ok.
func TestOfflineLineRefusedRoleFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"compact with a remote built-in default", "[models]\ncompact = \"" + defaultEndpoint() + "\"\n", `start refused: [models].compact names "` + defaultEndpoint() + `"`},
		{"quick with a remote main", locFarConfig("", "[models]\nmain = \"far\"\nquick = \"far\"\n"), `start refused: [models].quick names "far"`},
		{"compact", locFarConfig("", "[models]\ncompact = \"far\"\n"), `start refused: [models].compact names "far"`},
		{"quick", locFarConfig("", "[models]\nquick = \"far\"\n"), `start refused: [models].quick names "far"`},
		{"fallback", locFarConfig("", "[models]\nfallback = [\"far\"]\n"), `start refused: [models].fallback names "far"`},
		{"first of two", locFarConfig("", "[models]\nquick = \"far\"\ncompact = \"far\"\n"), `start refused: [models].compact names "far"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := offlineLine(t, tc.body, true)
			if got.Status != StatusFail || !strings.HasSuffix(got.Detail, "; "+tc.want) || !strings.HasPrefix(got.Detail, "on; allowed: ") {
				t.Errorf("offline line = %+v, want a fail ending %q", got, tc.want)
			}
			if off := offlineLine(t, tc.body, false); off.Status != StatusOK || off.Detail != "off" {
				t.Errorf("offline off: line = %+v, want {ok off}", off)
			}
		})
	}
}

// TestOfflineLineFailsDoctor: entry point Run with Failed. A refused role makes
// doctor itself fail (exit status), and the line is printed in the report grammar.
func TestOfflineLineFailsDoctor(t *testing.T) {
	chdirOutsideRepo(t)
	path := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, path, locFarConfig("", "[models]\ncompact = \"far\"\n"))
	out := Run(Options{LookPath: lookWithout(), GlobalConfigPath: path, Offline: true})
	if !Failed(out.Results) {
		t.Error("doctor passed with --offline and a remote compact")
	}
	if text := reportText(t, find(out.Results, "offline")); !lineGrammar.MatchString(strings.Split(text, "\n")[1]) {
		t.Errorf("offline line %q does not match the report grammar", text)
	}
}

// TestOfflineLineMainOnlyWarns: entry point Run. With offline on and the configured
// main as the only refusal, the line is a warn saying start needs --model naming an
// allowed endpoint (D-m7-d6-doctor-model-flag), naming the setting that holds the
// main: [provider].default for the built-in default, [models].main when that key is
// set. The line is in the report grammar. A refused
// compact, quick or fallback next to it makes the line a fail instead.
func TestOfflineLineMainOnlyWarns(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"built-in default", "", `start needs --model naming an allowed endpoint: [provider].default names "` + defaultEndpoint() + `"`},
		{"main", locFarConfig("", "[models]\nmain = \"far\"\n"), `start needs --model naming an allowed endpoint: [models].main names "far"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := offlineLine(t, tc.body, true)
			if got.Status != StatusWarn || !strings.HasSuffix(got.Detail, "; "+tc.want) || !strings.HasPrefix(got.Detail, "on; allowed: ") {
				t.Errorf("offline line = %+v, want a warn ending %q", got, tc.want)
			}
			if off := offlineLine(t, tc.body, false); off.Status != StatusOK || off.Detail != "off" {
				t.Errorf("offline off: line = %+v, want {ok off}", off)
			}
		})
	}

	chdirOutsideRepo(t)
	out := Run(Options{LookPath: lookWithout(), Offline: true})
	// Other lines can fail here (no repository, no tools); only the offline line is judged.
	if got := one(t, out.Results, "offline"); got.Status != StatusWarn {
		t.Errorf("offline line = %+v, want a warn", got)
	}
	if text := reportText(t, find(out.Results, "offline")); !lineGrammar.MatchString(strings.Split(text, "\n")[1]) {
		t.Errorf("offline line %q does not match the report grammar", text)
	}
}

// TestOfflineLineSkippedWithoutConfig: entry point Run. A config that does not
// load leaves nothing to list: the line is the same skipped warn as the key,
// model and context lines, even with --offline.
func TestOfflineLineSkippedWithoutConfig(t *testing.T) {
	chdirOutsideRepo(t)
	bad := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, bad, "this is = not [valid toml\n")
	out := Run(Options{LookPath: lookWithout(), GlobalConfigPath: bad, Offline: true})
	got := one(t, out.Results, "offline")
	if got.Status != StatusWarn || got.Detail != "skipped: config did not load" {
		t.Errorf("offline line = %+v, want {warn skipped: config did not load}", got)
	}
}

// TestOfflineLineMakesNoRequest: entry point Run. A loopback endpoint backed by a
// real local server and a remote one on a name that cannot resolve are both
// configured; doctor with --offline lists them and the server sees no request.
func TestOfflineLineMakesNoRequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)

	body := "[provider]\ndefault = \"loc\"\noffline = true\n" +
		"[provider.loc]\nbase_url = \"" + srv.URL + "/v1\"\napi = \"openai-chat\"\nauth = \"none\"\nmodel = \"m\"\ndiscover = true\n" +
		"[provider.far]\nbase_url = \"https://doctor-test.invalid/v1\"\napi = \"openai-chat\"\nauth = \"bearer\"\napi_key_env = \"FAR_KEY\"\nmodel = \"m\"\ndiscover = true\n"
	got := offlineLine(t, body, true)
	if got.Status != StatusOK || !strings.HasPrefix(got.Detail, "on; allowed: loc; refused: ") || !strings.Contains(got.Detail, "far") {
		t.Errorf("offline line = %+v", got)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the local server received %d requests, want 0", n)
	}
}
