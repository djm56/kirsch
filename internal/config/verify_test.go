package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// verifyWarns returns the warnings of kind WarnVerifyIgnored.
func verifyWarns(warns []Warning) []Warning {
	var out []Warning
	for _, w := range warns {
		if w.Kind == WarnVerifyIgnored {
			out = append(out, w)
		}
	}
	return out
}

// TestVerifyTestCommandGlobal (m8-d8 test 6) loads verify.test_command through
// Load of a global file. A valid list applies with no warning of any kind (the
// key is decoded, so it is not reported as unknown). An empty list means none,
// with no warning. Every bad form loads, leaves no command and returns exactly
// one WarnVerifyIgnored that names the key and does not repeat the value. The
// unmarshaler and checkVerifyCommand must agree on every row.
func TestVerifyTestCommandGlobal(t *testing.T) {
	rows := []struct {
		name string
		toml string // the value after "test_command = "
		want []string
		bad  bool
	}{
		{"valid", `["go", "test", "./..."]`, []string{"go", "test", "./..."}, false},
		{"one element", `["make"]`, []string{"make"}, false},
		{"empty list", `[]`, nil, false},
		{"thirty-two elements", "[" + strings.Repeat(`"a",`, 31) + `"a"]`, slices.Repeat([]string{"a"}, 32), false},
		{"256 bytes", `["` + strings.Repeat("a", 256) + `"]`, []string{strings.Repeat("a", 256)}, false},
		{"empty element", `["go", ""]`, nil, true},
		{"thirty-three elements", "[" + strings.Repeat(`"a",`, 32) + `"a"]`, nil, true},
		{"257 bytes", `["` + strings.Repeat("a", 257) + `"]`, nil, true},
		{"control character", `["go", "te\u001bst"]`, nil, true},
		{"newline", `["go", "a\nb"]`, nil, true},
		{"format character", `["go", "a\u202eb"]`, nil, true},
		{"a string", `"go test"`, nil, true},
		{"an integer", `5`, nil, true},
		{"mixed types", `["a", 1]`, nil, true},
		{"a table", `{ run = "go" }`, nil, true},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			cfg, warns, _ := loadLayers(t, "[verify]\ntest_command = "+r.toml+"\n", "")
			got := []string(cfg.Verify.TestCommand)
			if !slices.Equal(got, r.want) {
				t.Fatalf("command = %q, want %q", got, r.want)
			}
			vw := verifyWarns(warns)
			if !r.bad {
				if len(warns) != 0 {
					t.Fatalf("a valid value gave warnings: %v", warns)
				}
			} else {
				if len(vw) != 1 || len(warns) != 1 {
					t.Fatalf("want exactly one WarnVerifyIgnored, got %v", warns)
				}
				if vw[0].Key != "verify.test_command" || !strings.Contains(vw[0].Msg, "verify.test_command") {
					t.Errorf("warning does not name the key: %+v", vw[0])
				}
				if !strings.Contains(vw[0].String(), "verify.test_command") {
					t.Errorf("String() does not carry the message: %q", vw[0].String())
				}
				if strings.Contains(vw[0].Msg, "\x1b") || strings.Contains(vw[0].Msg, "\n") {
					t.Errorf("warning repeats raw value text: %q", vw[0].Msg)
				}
			}

			// The unmarshaler and checkVerifyCommand are one rule: decode the same
			// text generically and check it again.
			var generic map[string]any
			if _, err := toml.Decode("test_command = "+r.toml, &generic); err != nil {
				t.Fatalf("generic decode: %v", err)
			}
			argv, problem := checkVerifyCommand(generic["test_command"])
			if (problem != "") != r.bad {
				t.Errorf("checkVerifyCommand problem = %q, bad = %v", problem, r.bad)
			}
			if !slices.Equal(argv, r.want) {
				t.Errorf("checkVerifyCommand argv = %q, want %q", argv, r.want)
			}
		})
	}

	// Control for the "does not fail" half: a wrong-type section still fails the
	// load, which shows this test can see a failure.
	dir := t.TempDir()
	if _, _, err := Load(Options{GlobalPath: write(t, dir, "bad.toml", "ui = \"x\"\n")}); err == nil {
		t.Error("ui = \"x\" loaded; the control cannot see a failed load")
	}
}

// TestVerifyProjectKeyIgnored (m8-d8 test 7): a project file's [verify] gives
// exactly two WarnProjectIgnored warnings, for verify and verify.test_command,
// and the value is not applied whether or not the project is trusted. Control:
// the same table in the global file applies.
func TestVerifyProjectKeyIgnored(t *testing.T) {
	const body = "[verify]\ntest_command = [\"go\", \"test\"]\n"
	cfg, warns, resolve := loadLayers(t, "", body)

	var keys []string
	for _, w := range warns {
		if w.Kind != WarnProjectIgnored {
			t.Errorf("unexpected warning %+v", w)
			continue
		}
		keys = append(keys, w.Key)
	}
	slices.Sort(keys)
	if want := []string{"verify", "verify.test_command"}; !slices.Equal(keys, want) {
		t.Fatalf("project warning keys = %v, want %v", keys, want)
	}
	for _, trusted := range []bool{false, true} {
		resolve(trusted)
		if len(cfg.Verify.TestCommand) != 0 {
			t.Errorf("trusted=%v: project value applied: %q", trusted, cfg.Verify.TestCommand)
		}
	}

	gcfg, gwarns, _ := loadLayers(t, body, "")
	if len(gwarns) != 0 || !slices.Equal(gcfg.Verify.TestCommand, VerifyCommand{"go", "test"}) {
		t.Errorf("control: global value = %q, warnings %v", gcfg.Verify.TestCommand, gwarns)
	}
}
