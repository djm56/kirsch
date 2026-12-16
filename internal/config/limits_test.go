package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// limitFiles writes a global and a project config with the given bodies (an empty
// body writes no file) and loads them. It returns the loaded Config, Load's
// warnings and the two paths. Dotted keys at the top level of a body are valid
// TOML, which is how these tests write one key per line.
func limitFiles(t *testing.T, global, project string) (Config, []Warning, string, string) {
	t.Helper()
	dir := t.TempDir()
	var gp, pp string
	if global != "" {
		gp = write(t, dir, "global.toml", global)
	}
	if project != "" {
		pp = write(t, dir, filepath.Join("ws", ".kirsch", "config.toml"), project)
	}
	cfg, warns, err := Load(Options{GlobalPath: gp, ProjectPath: pp})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg, warns, gp, pp
}

// hasWarn reports whether some warning's text names every one of parts.
func hasWarn(warns []Warning, parts ...string) bool {
	for _, w := range warns {
		s := w.String()
		ok := true
		for _, p := range parts {
			if !strings.Contains(s, p) {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// valueOf returns the effective value of one limit key in cfg.
func valueOf(cfg Config, key string) int {
	if key == policyTimeoutKey {
		return cfg.Policy.DefaultCommandTimeoutSeconds
	}
	for _, s := range limitSpecs {
		if s.key == key {
			return *s.field(&cfg)
		}
	}
	panic("unknown limit key " + key)
}

// partners are lines a global file needs so that the key under test can sit at
// either end of its range without breaking one of the two pairs: a high
// keep_recent_turns needs a high min_turns, a low min_turns a low
// keep_recent_turns, and a low tools.max_command_timeout_seconds a low
// policy.default_command_timeout_seconds.
var partners = map[string]string{
	"compaction.keep_recent_turns":      "compaction.min_turns = 50\n",
	"compaction.min_turns":              "compaction.keep_recent_turns = 2\n",
	"tools.max_command_timeout_seconds": "policy.default_command_timeout_seconds = 5\n",
}

func TestLimitDefaults(t *testing.T) {
	cfg, warns, _, _ := limitFiles(t, "", "")
	if len(warns) != 0 {
		t.Fatalf("warnings with no files: %v", warns)
	}
	want := Limits{
		MaxToolRounds: 25, UnknownToolRetries: 2, LoopThreshold: 3,
		CompactionTriggerPercent: 75, CompactionKeepRecentTurns: 4, CompactionMinTurns: 6,
		CommandOutputKiB: 200, MaxCommandTimeoutSeconds: 300, ReadFileDefaultLines: 500,
		SearchMaxResults: 50, ListMaxEntries: 1000,
		ProviderRetryAttempts: 3, ProviderRequestTimeoutSeconds: 600,
		PasteWarnKiB: 8, PreviewLines: 10,
	}
	if got := cfg.Limits(); got != want {
		t.Errorf("Limits() = %+v\nwant %+v", got, want)
	}
	if got := Defaults().Limits(); got != want {
		t.Errorf("Defaults().Limits() = %+v, want %+v", got, want)
	}
	if len(limitSpecs) != 15 {
		t.Errorf("%d limit specs, want 15", len(limitSpecs))
	}
}

// TestLimitDefaultsSatisfyThePairs: the built-in values satisfy both pair rules.
// ResolveLimits relies on this: it falls back to the built-in values when a layer's
// pair breaks, and the result must always satisfy the rule.
func TestLimitDefaultsSatisfyThePairs(t *testing.T) {
	for _, p := range limitPairs {
		if a, b := limitDefault(p.a), limitDefault(p.b); !p.ok(a, b) {
			t.Errorf("the built-in %s = %d and %s = %d break the rule that %s", p.a, a, p.b, b, p.rule)
		}
	}
}

// TestLimitRangeGlobal: for every key, both ends of the range are accepted and a
// value one below or one above is ignored with a warning that names the key and
// the range; the built-in value stays.
func TestLimitRangeGlobal(t *testing.T) {
	for _, s := range limitSpecs {
		t.Run(s.key, func(t *testing.T) {
			for _, v := range []int{s.min, s.max} {
				cfg, warns, _, _ := limitFiles(t, fmt.Sprintf("%s%s = %d\n", partners[s.key], s.key, v), "")
				if got := valueOf(cfg, s.key); got != v {
					t.Errorf("%s = %d: effective %d, warnings %v", s.key, v, got, warns)
				}
				if hasWarn(warns, s.key) {
					t.Errorf("%s = %d: unexpected warning %v", s.key, v, warns)
				}
			}
			for _, v := range []int{s.min - 1, s.max + 1} {
				cfg, warns, _, _ := limitFiles(t, fmt.Sprintf("%s = %d\n", s.key, v), "")
				if got := valueOf(cfg, s.key); got != s.def {
					t.Errorf("%s = %d: effective %d, want the default %d", s.key, v, got, s.def)
				}
				if !hasWarn(warns, s.key, s.rangeText()) {
					t.Errorf("%s = %d: no warning naming the key and the range %s: %v", s.key, v, s.rangeText(), warns)
				}
			}
		})
	}
}

// TestLimitRangeProject is the same for the project layer, resolved as trusted
// so that only the range decides. Both ends of the range apply; a value one
// outside is ignored with a warning naming the file, the key and the range, and
// the default stays, as there is no global file here. (A global value beneath an
// out-of-range project value is TestLimitGlobalSurvivesOutOfRangeProject.) ui.*
// keys are ignored in a project file.
func TestLimitRangeProject(t *testing.T) {
	for _, s := range limitSpecs {
		t.Run(s.key, func(t *testing.T) {
			if s.dir == globalOnly {
				cfg, warns, _, _ := limitFiles(t, "", fmt.Sprintf("%s = %d\n", s.key, s.min+1))
				cfg.ResolveLimits(true)
				if got := valueOf(cfg, s.key); got != s.def {
					t.Errorf("project %s applied: %d", s.key, got)
				}
				if !hasWarn(warns, s.key, "ignored") {
					t.Errorf("no ignore warning for project %s: %v", s.key, warns)
				}
				return
			}
			for _, v := range []int{s.min, s.max} {
				cfg, warns, _, _ := limitFiles(t, partners[s.key], fmt.Sprintf("%s = %d\n", s.key, v))
				cfg.ResolveLimits(true)
				if got := valueOf(cfg, s.key); got != v {
					t.Errorf("project %s = %d: effective %d, warnings %v", s.key, v, got, warns)
				}
			}
			for _, v := range []int{s.min - 1, s.max + 1} {
				cfg, warns, _, pp := limitFiles(t, "", fmt.Sprintf("%s = %d\n", s.key, v))
				cfg.ResolveLimits(true)
				if got := valueOf(cfg, s.key); got != s.def {
					t.Errorf("project %s = %d: effective %d, want %d", s.key, v, got, s.def)
				}
				if !hasWarn(warns, pp, s.key, s.rangeText()) {
					t.Errorf("project %s = %d: no warning naming file, key and range: %v", s.key, v, warns)
				}
			}
		})
	}
}

// TestLimitGlobalSurvivesOutOfRangeProject: a global value sits beneath the
// project layer, and an out-of-range project value, which Load ignores, leaves it
// standing. For every key a project file may set, the global file sets the low end
// of the range (a value that is not the default, so it can be told apart), the
// project file sets a value one outside either end, and the value in force after a
// trusted resolve is still the global one, with the range warning from Load.
func TestLimitGlobalSurvivesOutOfRangeProject(t *testing.T) {
	for _, s := range limitSpecs {
		if s.dir == globalOnly {
			continue
		}
		t.Run(s.key, func(t *testing.T) {
			gv := s.min
			if gv == s.def {
				gv = s.max
			}
			for _, v := range []int{s.min - 1, s.max + 1} {
				cfg, warns, _, pp := limitFiles(t, fmt.Sprintf("%s%s = %d\n", partners[s.key], s.key, gv), fmt.Sprintf("%s = %d\n", s.key, v))
				cfg.ResolveLimits(true)
				if got := valueOf(cfg, s.key); got != gv {
					t.Errorf("global %d, project %d: effective %d, want the global value", gv, v, got)
				}
				if !hasWarn(warns, pp, s.key, s.rangeText()) {
					t.Errorf("project %d: no range warning naming file, key and range: %v", v, warns)
				}
			}
		})
	}
}

// TestLimitDirection: the direction rule of each key for a project value that is
// lower than, equal to and higher than the layer beneath, untrusted and trusted.
func TestLimitDirection(t *testing.T) {
	for _, s := range limitSpecs {
		if s.dir == globalOnly {
			continue
		}
		t.Run(s.key, func(t *testing.T) {
			resolve := func(v int, trusted bool) (int, []Warning) {
				cfg, _, _, _ := limitFiles(t, partners[s.key], fmt.Sprintf("%s = %d\n", s.key, v))
				w := cfg.ResolveLimits(trusted)
				return valueOf(cfg, s.key), w
			}
			low, high := s.min, s.max
			// The layer beneath is the default: the partner lines never set the key
			// under test.
			below := s.def
			if s.dir == lowerTighter {
				if got, w := resolve(low, false); got != low || hasWarn(w, s.key) {
					t.Errorf("untrusted lower: %d, warnings %v", got, w)
				}
				if got, w := resolve(below, false); got != below || hasWarn(w, s.key) {
					t.Errorf("untrusted equal: %d, warnings %v", got, w)
				}
				if got, w := resolve(high, false); got != below || !hasWarn(w, s.key, "run kirsch trust") {
					t.Errorf("untrusted higher: %d (want %d), warnings %v", got, below, w)
				}
				if got, w := resolve(high, true); got != high || hasWarn(w, s.key) {
					t.Errorf("trusted higher: %d, warnings %v", got, w)
				}
				return
			}
			// trustOnly: neither direction applies untrusted, both apply trusted.
			for _, v := range []int{low, high} {
				if got, w := resolve(v, false); got != below || !hasWarn(w, s.key, "run kirsch trust") {
					t.Errorf("untrusted %d: %d (want %d), warnings %v", v, got, below, w)
				}
				if got, w := resolve(v, true); got != v || hasWarn(w, s.key) {
					t.Errorf("trusted %d: %d, warnings %v", v, got, w)
				}
			}
		})
	}
}

// TestLimitDirectionAgainstGlobal: "the layers beneath" includes the global
// file, not only the default. A project value above the global one needs trust
// even when it is below the default.
func TestLimitDirectionAgainstGlobal(t *testing.T) {
	cfg, _, _, _ := limitFiles(t, "agent.max_tool_rounds = 5\n", "agent.max_tool_rounds = 10\n")
	if w := cfg.ResolveLimits(false); cfg.Agent.MaxToolRounds != 5 || !hasWarn(w, "agent.max_tool_rounds") {
		t.Errorf("untrusted: %d, warnings %v; want 5 and a warning", cfg.Agent.MaxToolRounds, w)
	}
	if w := cfg.ResolveLimits(true); cfg.Agent.MaxToolRounds != 10 || len(w) != 0 {
		t.Errorf("trusted: %d, warnings %v; want 10", cfg.Agent.MaxToolRounds, w)
	}
	// The same Config, resolved untrusted again, goes back: nothing sticks.
	if w := cfg.ResolveLimits(false); cfg.Agent.MaxToolRounds != 5 || len(w) != 1 {
		t.Errorf("untrusted again: %d, warnings %v", cfg.Agent.MaxToolRounds, w)
	}
}

// TestLimitLoadFailsClosed: Load alone, with no ResolveLimits call, never lets a
// project value that needs trust through, but does apply a tightening one.
func TestLimitLoadFailsClosed(t *testing.T) {
	cfg, warns, _, _ := limitFiles(t, "", "agent.max_tool_rounds = 100\ncompaction.trigger_percent = 60\ntools.search_max_results = 20\n")
	l := cfg.Limits()
	if l.MaxToolRounds != 25 || l.CompactionTriggerPercent != 75 || l.SearchMaxResults != 20 {
		t.Errorf("Load alone: %+v", l)
	}
	if hasWarn(warns, "not applied") {
		t.Errorf("Load returned trust-dependent warnings: %v", warns)
	}
}

// TestLimitUIGlobalOnly: [ui] limits in a project file get the warning of a key
// outside the project allowlist; in the global file they apply.
func TestLimitUIGlobalOnly(t *testing.T) {
	cfg, warns, _, pp := limitFiles(t, "ui.preview_lines = 20\n", "ui.preview_lines = 5\nui.paste_warn_kib = 2\n")
	cfg.ResolveLimits(true)
	if cfg.UI.PreviewLines != 20 || cfg.UI.PasteWarnKiB != 8 {
		t.Errorf("ui = %+v", cfg.UI)
	}
	for _, k := range []string{"ui.preview_lines", "ui.paste_warn_kib"} {
		if !hasWarn(warns, pp, k, "project config may set only") {
			t.Errorf("no outside-allowlist warning for %s: %v", k, warns)
		}
	}
}

// TestLimitPairKeepMinTurns: keep_recent_turns must be less than min_turns. The
// offending layer is the highest that set either key; its keys of the pair are
// dropped, with a warning naming both keys, and the next layer's values stay.
func TestLimitPairKeepMinTurns(t *testing.T) {
	const keep, min = "compaction.keep_recent_turns", "compaction.min_turns"
	t.Run("global keep at or above the default min", func(t *testing.T) {
		cfg, _, gp, _ := limitFiles(t, keep+" = 10\n", "")
		w := cfg.ResolveLimits(false)
		if cfg.Compaction.KeepRecentTurns != 4 || cfg.Compaction.MinTurns != 6 {
			t.Errorf("got keep %d min %d, want the defaults 4 and 6", cfg.Compaction.KeepRecentTurns, cfg.Compaction.MinTurns)
		}
		if !hasWarn(w, gp, keep, min, "global") {
			t.Errorf("warnings %v", w)
		}
	})
	t.Run("global min at the default keep", func(t *testing.T) {
		cfg, _, gp, _ := limitFiles(t, min+" = 4\n", "")
		w := cfg.ResolveLimits(false)
		if cfg.Compaction.KeepRecentTurns != 4 || cfg.Compaction.MinTurns != 6 || !hasWarn(w, gp, keep, min) {
			t.Errorf("keep %d min %d warnings %v", cfg.Compaction.KeepRecentTurns, cfg.Compaction.MinTurns, w)
		}
	})
	t.Run("global sets both and drops both", func(t *testing.T) {
		cfg, _, _, _ := limitFiles(t, keep+" = 9\n"+min+" = 8\n", "")
		w := cfg.ResolveLimits(false)
		if cfg.Compaction.KeepRecentTurns != 4 || cfg.Compaction.MinTurns != 6 || len(w) != 1 || !hasWarn(w, keep, min) {
			t.Errorf("keep %d min %d warnings %v", cfg.Compaction.KeepRecentTurns, cfg.Compaction.MinTurns, w)
		}
	})
	t.Run("project min breaks a good global pair", func(t *testing.T) {
		cfg, _, _, pp := limitFiles(t, keep+" = 8\n"+min+" = 10\n", min+" = 6\n")
		w := cfg.ResolveLimits(true)
		if cfg.Compaction.KeepRecentTurns != 8 || cfg.Compaction.MinTurns != 10 {
			t.Errorf("keep %d min %d, want the global 8 and 10", cfg.Compaction.KeepRecentTurns, cfg.Compaction.MinTurns)
		}
		if len(w) != 1 || !hasWarn(w, pp, keep, min, "project") {
			t.Errorf("warnings %v", w)
		}
	})
	t.Run("project keep breaks the default min", func(t *testing.T) {
		cfg, _, _, pp := limitFiles(t, "", keep+" = 12\n")
		w := cfg.ResolveLimits(true)
		if cfg.Compaction.KeepRecentTurns != 4 || !hasWarn(w, pp, keep, min) {
			t.Errorf("keep %d warnings %v", cfg.Compaction.KeepRecentTurns, w)
		}
	})
	t.Run("project drop still leaves the global layer broken", func(t *testing.T) {
		cfg, _, gp, pp := limitFiles(t, keep+" = 10\n", min+" = 9\n")
		w := cfg.ResolveLimits(true)
		if cfg.Compaction.KeepRecentTurns != 4 || cfg.Compaction.MinTurns != 6 {
			t.Errorf("keep %d min %d, want 4 and 6", cfg.Compaction.KeepRecentTurns, cfg.Compaction.MinTurns)
		}
		if len(w) != 2 || !hasWarn(w, pp, "project") || !hasWarn(w, gp, "global") {
			t.Errorf("warnings %v", w)
		}
	})
	t.Run("untrusted project cannot reach the pair", func(t *testing.T) {
		cfg, _, _, _ := limitFiles(t, "", min+" = 4\n")
		w := cfg.ResolveLimits(false)
		if cfg.Compaction.MinTurns != 6 || hasWarn(w, "break the rule") {
			t.Errorf("min %d warnings %v", cfg.Compaction.MinTurns, w)
		}
	})
}

// TestLimitPairTimeouts: policy.default_command_timeout_seconds must not be more
// than tools.max_command_timeout_seconds.
func TestLimitPairTimeouts(t *testing.T) {
	const def, max = "policy.default_command_timeout_seconds", "tools.max_command_timeout_seconds"
	t.Run("global max below the default timeout", func(t *testing.T) {
		cfg, _, gp, _ := limitFiles(t, max+" = 30\n", "")
		w := cfg.ResolveLimits(false)
		if cfg.Tools.MaxCommandTimeoutSeconds != 300 || cfg.Policy.DefaultCommandTimeoutSeconds != 60 || !hasWarn(w, gp, def, max, "global") {
			t.Errorf("max %d default %d warnings %v", cfg.Tools.MaxCommandTimeoutSeconds, cfg.Policy.DefaultCommandTimeoutSeconds, w)
		}
	})
	t.Run("global default timeout above the default max", func(t *testing.T) {
		cfg, _, gp, _ := limitFiles(t, def+" = 400\n", "")
		w := cfg.ResolveLimits(false)
		if cfg.Policy.DefaultCommandTimeoutSeconds != 60 || cfg.Tools.MaxCommandTimeoutSeconds != 300 || !hasWarn(w, gp, def, max) {
			t.Errorf("default %d max %d warnings %v", cfg.Policy.DefaultCommandTimeoutSeconds, cfg.Tools.MaxCommandTimeoutSeconds, w)
		}
	})
	t.Run("global pair is fine at equal values", func(t *testing.T) {
		cfg, _, _, _ := limitFiles(t, def+" = 100\n"+max+" = 100\n", "")
		if w := cfg.ResolveLimits(false); len(w) != 0 || cfg.Policy.DefaultCommandTimeoutSeconds != 100 || cfg.Tools.MaxCommandTimeoutSeconds != 100 {
			t.Errorf("default %d max %d warnings %v", cfg.Policy.DefaultCommandTimeoutSeconds, cfg.Tools.MaxCommandTimeoutSeconds, w)
		}
	})
	t.Run("project lowers max below the default timeout, untrusted", func(t *testing.T) {
		cfg, _, _, pp := limitFiles(t, "", max+" = 30\n")
		w := cfg.ResolveLimits(false)
		if cfg.Tools.MaxCommandTimeoutSeconds != 300 || cfg.Policy.DefaultCommandTimeoutSeconds != 60 {
			t.Errorf("max %d default %d, want 300 and 60", cfg.Tools.MaxCommandTimeoutSeconds, cfg.Policy.DefaultCommandTimeoutSeconds)
		}
		if len(w) != 1 || !hasWarn(w, pp, def, max, "project") {
			t.Errorf("warnings %v", w)
		}
	})
	t.Run("project lowers max below a global default timeout", func(t *testing.T) {
		cfg, _, _, pp := limitFiles(t, def+" = 120\n", max+" = 100\n")
		w := cfg.ResolveLimits(false)
		if cfg.Tools.MaxCommandTimeoutSeconds != 300 || cfg.Policy.DefaultCommandTimeoutSeconds != 120 || !hasWarn(w, pp, def, max) {
			t.Errorf("max %d default %d warnings %v", cfg.Tools.MaxCommandTimeoutSeconds, cfg.Policy.DefaultCommandTimeoutSeconds, w)
		}
	})
	t.Run("project lowers max to a value that fits", func(t *testing.T) {
		cfg, _, _, _ := limitFiles(t, "", max+" = 60\n")
		if w := cfg.ResolveLimits(false); cfg.Tools.MaxCommandTimeoutSeconds != 60 || len(w) != 0 {
			t.Errorf("max %d warnings %v", cfg.Tools.MaxCommandTimeoutSeconds, w)
		}
	})
}

// TestLimitResolveIdempotent: the same state twice gives the same values and
// warnings, and a Config that never went through Load is left alone.
func TestLimitResolveIdempotent(t *testing.T) {
	cfg, _, _, _ := limitFiles(t, "compaction.keep_recent_turns = 10\n", "agent.max_tool_rounds = 100\n")
	w1 := cfg.ResolveLimits(false)
	l1 := cfg.Limits()
	w2 := cfg.ResolveLimits(false)
	if l2 := cfg.Limits(); l1 != l2 || len(w1) != len(w2) {
		t.Errorf("second resolve differs: %+v vs %+v, %d vs %d warnings", l1, l2, len(w1), len(w2))
	}
	hand := Defaults()
	hand.Agent.MaxToolRounds = 7
	if w := hand.ResolveLimits(true); hand.Agent.MaxToolRounds != 7 || w != nil {
		t.Errorf("a hand-built Config was changed: %d, %v", hand.Agent.MaxToolRounds, w)
	}
}

// TestLimitUnknownAndSecretKeys: unknown keys warn and never stop the start, the
// fixed items of amendment 115 (4) stay unknown keys, and a credential-shaped key
// still errors before anything else.
func TestLimitUnknownAndSecretKeys(t *testing.T) {
	_, warns, gp, _ := limitFiles(t, "agent.bogus = 1\ntools.git_diff_max_bytes = 5\nmodel.unknown_context_window = 9\n", "")
	for _, k := range []string{"agent.bogus", "tools.git_diff_max_bytes", "model.unknown_context_window"} {
		if !hasWarn(warns, gp, "unknown key", k) {
			t.Errorf("no unknown-key warning for %s: %v", k, warns)
		}
	}
	_, pwarns, _, pp := limitFiles(t, "", "tools.git_diff_max_bytes = 5\nagent.bogus = 1\n")
	for _, k := range []string{"tools.git_diff_max_bytes", "agent.bogus"} {
		if !hasWarn(pwarns, pp, k) {
			t.Errorf("no ignore warning for project %s: %v", k, pwarns)
		}
	}
	dir := t.TempDir()
	for _, body := range []string{"tools.api_key = \"x\"\n", "agent.token = 3\n"} {
		p := write(t, dir, "secret.toml", body)
		if _, _, err := Load(Options{GlobalPath: p}); err == nil || !strings.Contains(err.Error(), "looks like a credential") {
			t.Errorf("%q: err = %v", body, err)
		}
		if _, _, err := Load(Options{ProjectPath: write(t, dir, filepath.Join("w", ".kirsch", "config.toml"), body)}); err == nil || !strings.Contains(err.Error(), "looks like a credential") {
			t.Errorf("project %q: err = %v", body, err)
		}
	}
}

// TestLimitProjectWrongType: a project value that is not a whole number is
// ignored with a warning naming the key.
func TestLimitProjectWrongType(t *testing.T) {
	cfg, warns, _, _ := limitFiles(t, "", "agent.max_tool_rounds = \"ten\"\ntools.search_max_results = 12.5\n")
	cfg.ResolveLimits(true)
	if cfg.Agent.MaxToolRounds != 25 || cfg.Tools.SearchMaxResults != 50 {
		t.Errorf("limits = %+v", cfg.Limits())
	}
	for _, k := range []string{"agent.max_tool_rounds", "tools.search_max_results"} {
		if !hasWarn(warns, k, "whole number") {
			t.Errorf("no warning for %s: %v", k, warns)
		}
	}
}

// TestLimitFlagsStillWin: a flag keeps its place after the files, and a flag
// Config's zero limit fields override nothing.
func TestLimitFlagsStillWin(t *testing.T) {
	dir := t.TempDir()
	gp := write(t, dir, "g.toml", "agent.max_tool_rounds = 7\n[provider]\ndefault = \"opencode\"\n")
	flags := &Config{}
	flags.Provider.Default = "anthropic"
	cfg, _, err := Load(Options{GlobalPath: gp, Flags: flags})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.Default != "anthropic" || cfg.Agent.MaxToolRounds != 7 {
		t.Errorf("default %q rounds %d", cfg.Provider.Default, cfg.Agent.MaxToolRounds)
	}
}

// TestLimitProviderKeys: the two [provider] keys decode beside the endpoint
// tables, and a non-integer value is an error.
func TestLimitProviderKeys(t *testing.T) {
	cfg, warns, _, _ := limitFiles(t, "[provider]\nretry_attempts = 2\nrequest_timeout_seconds = 90\n[provider.mine]\nbase_url = \"https://x.example/v1\"\n", "")
	if cfg.Provider.RetryAttempts != 2 || cfg.Provider.RequestTimeoutSeconds != 90 || hasWarn(warns, "unknown") {
		t.Errorf("provider limits %d %d, warnings %v", cfg.Provider.RetryAttempts, cfg.Provider.RequestTimeoutSeconds, warns)
	}
	if _, ok := cfg.Provider.Endpoints["mine"]; !ok {
		t.Error("endpoint table next to the limits was lost")
	}
	p := write(t, t.TempDir(), "bad.toml", "[provider]\nretry_attempts = \"three\"\n")
	if _, _, err := Load(Options{GlobalPath: p}); err == nil || !strings.Contains(err.Error(), "retry_attempts") {
		t.Errorf("err = %v", err)
	}
}
