package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// offlineLocalConfig is a global config whose main endpoint "lm" is on loopback
// (nothing listens there; the start is refused or stops before any request), with
// extra appended. offline is written as [provider] offline when true.
func offlineLocalConfig(offline bool, extra string) string {
	s := "[provider]\ndefault = \"lm\"\n"
	if offline {
		s += "offline = true\n"
	}
	return s + "\n[provider.lm]\napi = \"openai-chat\"\nbase_url = \"http://127.0.0.1:1/v1\"\nauth = \"none\"\nmodel = \"m\"\n" + extra
}

// TestRunOfflineRefusesAtStart: entry point run with no subcommand, against a real
// repository. Each row is a start that offline mode must refuse before the TUI is
// built, with an error naming the role (or flag) and the endpoint: the built-in
// remote default under [provider] offline = true and under --offline, a remote
// fallback, compact and quick role, and a remote --model. A value of the wrong type
// for provider.offline fails the load with the message that names the key.
func TestRunOfflineRefusesAtStart(t *testing.T) {
	repo := gitRepoOrSkip(t)
	for _, tc := range []struct {
		name   string
		config string
		args   []string
		want   []string
	}{
		{"config true, remote default", "[provider]\noffline = true\n", nil, []string{"offline:", "[provider].default", `"opencode"`}},
		{"flag, remote default", "", []string{"--offline"}, []string{"offline:", "[provider].default", `"opencode"`}},
		{"remote fallback", offlineLocalConfig(true, "\n[models]\nfallback = [\"anthropic\"]\n"), nil, []string{"offline:", "[models].fallback", `"anthropic"`}},
		{"remote compact", offlineLocalConfig(true, "\n[models]\ncompact = \"anthropic\"\n"), nil, []string{"offline:", "[models].compact", `"anthropic"`}},
		{"remote quick", offlineLocalConfig(true, "\n[models]\nquick = \"opencode\"\n"), nil, []string{"offline:", "[models].quick", `"opencode"`}},
		{"remote --model", offlineLocalConfig(true, ""), []string{"--model=anthropic"}, []string{"offline:", "--model", `"anthropic"`}},
		{"flag with remote fallback", offlineLocalConfig(false, "\n[models]\nfallback = [\"anthropic\"]\n"), []string{"--offline"}, []string{"offline:", "[models].fallback", `"anthropic"`}},
		{"wrong type", "[provider]\noffline = \"yes\"\n", nil, []string{"provider.offline must be true or false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgHome := isolatedEnv(t)
			if tc.config != "" {
				writeUserConfig(t, cfgHome, tc.config)
			}
			var stdout, stderr bytes.Buffer
			err := run(append([]string{"--workspace", repo}, tc.args...), &stdout, &stderr)
			if err == nil {
				t.Fatal("run = nil, want the start refused")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			for _, banned := range []string{"network", "internet"} {
				if strings.Contains(strings.ToLower(err.Error()), banned) {
					t.Errorf("error %q mentions %q", err, banned)
				}
			}
		})
	}
}

// TestRunOfflineModelFlagStart: entry point run with no subcommand, against a real
// repository (D-m7-d6-model-flag-suffices). With offline on and the built-in remote
// default as the configured main, --model naming a loopback endpoint passes the
// offline start check: whatever the run returns afterwards (there is no terminal
// in a test), it is not an offline refusal. The same config with no --model is
// refused naming [provider].default (the control), and --model with a remote
// compact is refused naming [models].compact.
func TestRunOfflineModelFlagStart(t *testing.T) {
	repo := gitRepoOrSkip(t)
	// lm is on loopback; [provider].default is left at its remote built-in.
	const base = "[provider]\noffline = true\n\n[provider.lm]\napi = \"openai-chat\"\nbase_url = \"http://127.0.0.1:1/v1\"\nauth = \"none\"\nmodel = \"m\"\n"
	for _, tc := range []struct {
		name        string
		config      string
		args        []string
		wantRefusal string // "" means the offline check must pass
	}{
		{"--model loopback, remote default", base, []string{"--model=lm"}, ""},
		{"no --model, remote default", base, nil, "[provider].default"},
		{"--model loopback, remote compact", base + "\n[models]\ncompact = \"anthropic\"\n", []string{"--model=lm"}, "[models].compact"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgHome := isolatedEnv(t)
			writeUserConfig(t, cfgHome, tc.config)
			var stdout, stderr bytes.Buffer
			done := make(chan error, 1)
			go func() {
				done <- run(append([]string{"--workspace", repo}, tc.args...), &stdout, &stderr)
			}()
			var err error
			select {
			case err = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("run did not return: the start passed the offline check and the TUI is waiting")
			}
			if tc.wantRefusal == "" {
				if err != nil && strings.Contains(err.Error(), "offline:") {
					t.Errorf("run = %v, want no offline refusal", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "offline:") || !strings.Contains(err.Error(), tc.wantRefusal) {
				t.Errorf("run = %v, want an offline refusal naming %s", err, tc.wantRefusal)
			}
		})
	}
}

// TestUsageTextListsOfflineFlag: entry point run with --help. The help text names
// --offline.
func TestUsageTextListsOfflineFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "--offline ") {
		t.Errorf("help lacks --offline:\n%s", stdout.String())
	}
}

// TestModelsOfflineSkipsRemoteDiscovery: entry point run with "models". Two
// discover endpoints: "lm" on a loopback httptest server and "remote" on a host
// that is not loopback. Offline (the flag, or [provider] offline = true), only lm
// is asked: its discovered row is listed, stderr is empty (a failed attempt at
// remote would print a "discovery failed" line), and remote's configured row is
// still listed with no discovered rows. The JSON keeps its key set. The server's
// count shows lm was asked exactly once per run.
func TestModelsOfflineSkipsRemoteDiscovery(t *testing.T) {
	const remoteConfig = "\n[provider.remote]\napi = \"openai-chat\"\nbase_url = \"https://remote.invalid/v1\"\nauth = \"none\"\nmodel = \"rem-model\"\ndiscover = true\n"
	for _, tc := range []struct {
		name    string
		offline bool // [provider] offline = true in the file
		args    []string
	}{
		{"flag", false, []string{"--offline"}},
		{"config", true, nil},
		{"flag as json", false, []string{"--offline", "--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgHome := isolatedEnv(t)
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = w.Write([]byte(`{"data":[{"id":"m"},{"id":"loc-two"}]}`))
			}))
			t.Cleanup(srv.Close)
			cfg := "[provider]\n"
			if tc.offline {
				cfg += "offline = true\n"
			}
			cfg += "\n[provider.lm]\napi = \"openai-chat\"\nbase_url = \"" + srv.URL + "/v1\"\nauth = \"none\"\nmodel = \"m\"\ndiscover = true\n" + remoteConfig
			writeUserConfig(t, cfgHome, cfg)

			stdout, stderr, err := modelsRun(t, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty (no attempt at the remote endpoint)", stderr)
			}
			if n := hits.Load(); n != 1 {
				t.Errorf("the loopback server was asked %d times, want 1", n)
			}
			if !strings.Contains(stdout, "loc-two") || !strings.Contains(stdout, "rem-model") {
				t.Errorf("stdout lacks the loopback discovered row or the remote configured row: %q", stdout)
			}
			if !containsJSON(stdout) {
				// Table form: the remote endpoint has only its configured row.
				remote := 0
				for _, cells := range tableCells(stdout) {
					if cells[0] == "remote" {
						remote++
					}
				}
				if remote != 1 {
					t.Errorf("remote has %d rows, want only its configured row: %q", remote, stdout)
				}
			} else {
				var rows []modelRow
				if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
					t.Fatal(err)
				}
				remote := 0
				for _, r := range rows {
					if r.Endpoint == "remote" {
						remote++
						if r.Discovered {
							t.Errorf("a discovered row for the remote endpoint: %+v", r)
						}
					}
				}
				if remote != 1 {
					t.Errorf("remote has %d rows, want only its configured row", remote)
				}
			}
		})
	}
}

// containsJSON reports whether out is the --json form (a JSON array).
func containsJSON(out string) bool { return strings.HasPrefix(strings.TrimSpace(out), "[") }
