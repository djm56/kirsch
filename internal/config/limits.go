package config

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// This file holds the fifteen tunable limits of plan amendment 115 (3): their
// defaults, ranges, the per-layer range check, the direction rules for a project
// file, the two cross-key pairs and the resolution of all of it once the caller
// knows whether the project is trusted (amendments 115 and 117).
//
// The values live in Config's sections (Agent, Compaction, Tools, UI and two
// Provider fields), and consumers read them through Config.Limits. What the
// sections hold depends on how far resolution has gone: Load leaves them at the
// result of ResolveLimits(false), which applies nothing from a project file that
// needs trust, and the caller then calls ResolveLimits with the real trust
// state. Nothing a project file could loosen ever reaches a section before the
// caller says the project is trusted.

// defaultCommandTimeoutSeconds is the built-in policy.default_command_timeout_seconds.
// It is not one of the fifteen limits, but the second pair is checked against it.
const defaultCommandTimeoutSeconds = 60

// policyTimeoutKey is the key that takes part in the second pair. It is global
// only, so no project layer ever holds it.
const policyTimeoutKey = "policy.default_command_timeout_seconds"

// limitDir is how a project file may change a limit (amendment 115 (3)).
type limitDir int

const (
	// lowerTighter: a project value at or below the value from the layers beneath
	// applies without trust; a higher one applies only when trusted.
	lowerTighter limitDir = iota
	// trustOnly: a project value, in either direction, applies only when trusted.
	trustOnly
	// globalOnly: a project file may not set the key at all.
	globalOnly
)

// limitSpec describes one limit: its key, built-in default, inclusive range, the
// direction rule for a project file, and a pointer to the Config field that holds
// its value.
type limitSpec struct {
	key      string
	def      int
	min, max int
	dir      limitDir
	field    func(*Config) *int
}

// section returns the table name of the key ("agent" for "agent.max_tool_rounds").
func (s limitSpec) section() string { return strings.SplitN(s.key, ".", 2)[0] }

// leaf returns the key's name inside its table.
func (s limitSpec) leaf() string { return strings.SplitN(s.key, ".", 2)[1] }

// inRange reports whether v is inside the key's inclusive range.
func (s limitSpec) inRange(v int64) bool { return v >= int64(s.min) && v <= int64(s.max) }

// rangeText words the range for a warning.
func (s limitSpec) rangeText() string { return fmt.Sprintf("%d-%d", s.min, s.max) }

// limitSpecs lists the fifteen limits, in the order of amendment 115 (3). The
// defaults equal the values the code used before the keys existed.
var limitSpecs = []limitSpec{
	{"agent.max_tool_rounds", 25, 1, 200, lowerTighter, func(c *Config) *int { return &c.Agent.MaxToolRounds }},
	{"agent.unknown_tool_retries", 2, 0, 5, lowerTighter, func(c *Config) *int { return &c.Agent.UnknownToolRetries }},
	{"agent.loop_threshold", 3, 2, 10, lowerTighter, func(c *Config) *int { return &c.Agent.LoopThreshold }},
	{"compaction.trigger_percent", 75, 50, 90, trustOnly, func(c *Config) *int { return &c.Compaction.TriggerPercent }},
	{"compaction.keep_recent_turns", 4, 2, 20, trustOnly, func(c *Config) *int { return &c.Compaction.KeepRecentTurns }},
	{"compaction.min_turns", 6, 4, 50, trustOnly, func(c *Config) *int { return &c.Compaction.MinTurns }},
	{"tools.command_output_kib", 200, 16, 1024, lowerTighter, func(c *Config) *int { return &c.Tools.CommandOutputKiB }},
	{"tools.max_command_timeout_seconds", 300, 10, 1800, lowerTighter, func(c *Config) *int { return &c.Tools.MaxCommandTimeoutSeconds }},
	{"tools.read_file_default_lines", 500, 50, 5000, lowerTighter, func(c *Config) *int { return &c.Tools.ReadFileDefaultLines }},
	{"tools.search_max_results", 50, 10, 500, lowerTighter, func(c *Config) *int { return &c.Tools.SearchMaxResults }},
	{"tools.list_max_entries", 1000, 100, 10000, lowerTighter, func(c *Config) *int { return &c.Tools.ListMaxEntries }},
	{"provider.retry_attempts", 3, 1, 6, lowerTighter, func(c *Config) *int { return &c.Provider.RetryAttempts }},
	{"provider.request_timeout_seconds", 600, 30, 3600, trustOnly, func(c *Config) *int { return &c.Provider.RequestTimeoutSeconds }},
	{"ui.paste_warn_kib", 8, 1, 1024, globalOnly, func(c *Config) *int { return &c.UI.PasteWarnKiB }},
	{"ui.preview_lines", 10, 3, 100, globalOnly, func(c *Config) *int { return &c.UI.PreviewLines }},
}

// limitDefault returns the built-in value of a limit key or of policyTimeoutKey.
func limitDefault(key string) int {
	if key == policyTimeoutKey {
		return defaultCommandTimeoutSeconds
	}
	for _, s := range limitSpecs {
		if s.key == key {
			return s.def
		}
	}
	return 0
}

// limitPair is a rule between two keys that is checked after the layers merge.
type limitPair struct {
	a, b string
	ok   func(a, b int) bool
	rule string
}

// limitPairs are the two rules of amendment 115 (3), "Pairs checked after the
// layers merge".
var limitPairs = []limitPair{
	{
		a: "compaction.keep_recent_turns", b: "compaction.min_turns",
		ok:   func(a, b int) bool { return a < b },
		rule: "compaction.keep_recent_turns must be less than compaction.min_turns",
	},
	{
		a: policyTimeoutKey, b: "tools.max_command_timeout_seconds",
		ok:   func(a, b int) bool { return a <= b },
		rule: "policy.default_command_timeout_seconds must not be more than tools.max_command_timeout_seconds",
	},
}

// AgentConfig holds the [agent] limits. Read through Config.Limits.
type AgentConfig struct {
	MaxToolRounds      int `toml:"max_tool_rounds"`
	UnknownToolRetries int `toml:"unknown_tool_retries"`
	LoopThreshold      int `toml:"loop_threshold"`
}

// CompactionConfig holds the [compaction] limits. Read through Config.Limits.
type CompactionConfig struct {
	TriggerPercent  int `toml:"trigger_percent"`
	KeepRecentTurns int `toml:"keep_recent_turns"`
	MinTurns        int `toml:"min_turns"`
}

// ToolsConfig holds the [tools] limits. Read through Config.Limits.
type ToolsConfig struct {
	CommandOutputKiB         int `toml:"command_output_kib"`
	MaxCommandTimeoutSeconds int `toml:"max_command_timeout_seconds"`
	ReadFileDefaultLines     int `toml:"read_file_default_lines"`
	SearchMaxResults         int `toml:"search_max_results"`
	ListMaxEntries           int `toml:"list_max_entries"`
}

// Limits is the fifteen effective limits as one flat value, which the consumers
// (the agent, compaction, the tools, the provider client and the TUI) are given.
// Obtain it with Config.Limits after the caller has called ResolveLimits with the
// trust state.
type Limits struct {
	MaxToolRounds                 int // agent.max_tool_rounds
	UnknownToolRetries            int // agent.unknown_tool_retries
	LoopThreshold                 int // agent.loop_threshold
	CompactionTriggerPercent      int // compaction.trigger_percent
	CompactionKeepRecentTurns     int // compaction.keep_recent_turns
	CompactionMinTurns            int // compaction.min_turns
	CommandOutputKiB              int // tools.command_output_kib
	MaxCommandTimeoutSeconds      int // tools.max_command_timeout_seconds
	ReadFileDefaultLines          int // tools.read_file_default_lines
	SearchMaxResults              int // tools.search_max_results
	ListMaxEntries                int // tools.list_max_entries
	ProviderRetryAttempts         int // provider.retry_attempts
	ProviderRequestTimeoutSeconds int // provider.request_timeout_seconds
	PasteWarnKiB                  int // ui.paste_warn_kib
	PreviewLines                  int // ui.preview_lines
}

// Limits returns the effective limits held in c's sections. It reads what is
// there: call ResolveLimits first with the project's trust state, or the values
// are the fail-closed ones Load left (nothing from a project file that needs trust).
func (c Config) Limits() Limits {
	return Limits{
		MaxToolRounds:                 c.Agent.MaxToolRounds,
		UnknownToolRetries:            c.Agent.UnknownToolRetries,
		LoopThreshold:                 c.Agent.LoopThreshold,
		CompactionTriggerPercent:      c.Compaction.TriggerPercent,
		CompactionKeepRecentTurns:     c.Compaction.KeepRecentTurns,
		CompactionMinTurns:            c.Compaction.MinTurns,
		CommandOutputKiB:              c.Tools.CommandOutputKiB,
		MaxCommandTimeoutSeconds:      c.Tools.MaxCommandTimeoutSeconds,
		ReadFileDefaultLines:          c.Tools.ReadFileDefaultLines,
		SearchMaxResults:              c.Tools.SearchMaxResults,
		ListMaxEntries:                c.Tools.ListMaxEntries,
		ProviderRetryAttempts:         c.Provider.RetryAttempts,
		ProviderRequestTimeoutSeconds: c.Provider.RequestTimeoutSeconds,
		PasteWarnKiB:                  c.UI.PasteWarnKiB,
		PreviewLines:                  c.UI.PreviewLines,
	}
}

// WithDefaults returns l with unset values replaced by the built-in ones, for a
// consumer that may be given a Config not built by Load or Defaults (a test's
// hand-built Config, whose sections are all zero). A Limits that is entirely zero
// becomes the defaults. Otherwise a field below its range minimum is replaced by
// its default; agent.unknown_tool_retries, whose range starts at 0, is kept as
// given. A Config from Load or Defaults is already in range, so it is unchanged.
func (l Limits) WithDefaults() Limits {
	d := Defaults().Limits()
	if l == (Limits{}) {
		return d
	}
	fix := func(v *int, def, min int) {
		if *v < min {
			*v = def
		}
	}
	fix(&l.MaxToolRounds, d.MaxToolRounds, 1)
	fix(&l.LoopThreshold, d.LoopThreshold, 2)
	fix(&l.CompactionTriggerPercent, d.CompactionTriggerPercent, 1)
	fix(&l.CompactionKeepRecentTurns, d.CompactionKeepRecentTurns, 1)
	fix(&l.CompactionMinTurns, d.CompactionMinTurns, 1)
	fix(&l.CommandOutputKiB, d.CommandOutputKiB, 1)
	fix(&l.MaxCommandTimeoutSeconds, d.MaxCommandTimeoutSeconds, 1)
	fix(&l.ReadFileDefaultLines, d.ReadFileDefaultLines, 1)
	fix(&l.SearchMaxResults, d.SearchMaxResults, 1)
	fix(&l.ListMaxEntries, d.ListMaxEntries, 1)
	fix(&l.ProviderRetryAttempts, d.ProviderRetryAttempts, 1)
	fix(&l.ProviderRequestTimeoutSeconds, d.ProviderRequestTimeoutSeconds, 1)
	fix(&l.PasteWarnKiB, d.PasteWarnKiB, 1)
	fix(&l.PreviewLines, d.PreviewLines, 1)
	if l.UnknownToolRetries < 0 {
		l.UnknownToolRetries = d.UnknownToolRetries
	}
	return l
}

// limitLayers is what Load keeps of each file layer so ResolveLimits can rebuild
// the effective values for any trust state. Values here have passed their range
// check; they are the layers' own values, before direction and pair rules.
type limitLayers struct {
	// loaded is true once Load has run. A Config built by hand has no layers, and
	// ResolveLimits leaves it alone.
	loaded bool
	// global holds the keys the global file set (the fifteen, and policyTimeoutKey).
	global map[string]int
	// project holds the keys the project file set, from the keys a project file may
	// set. Nothing here has been applied; direction and trust decide that.
	project map[string]int

	globalPath, projectPath string
}

// noteGlobalLimits range-checks the limit keys the global file set, after the
// file was decoded into cfg. A value outside its range is put back to the
// built-in default (the layer below the global file) with a warning naming the
// key and the range; a good value is recorded in the global layer.
func (c *Config) noteGlobalLimits(md toml.MetaData, path string) []Warning {
	var warns []Warning
	if c.limits.global == nil {
		c.limits.global = map[string]int{}
	}
	c.limits.globalPath = path
	for _, s := range limitSpecs {
		if !md.IsDefined(s.section(), s.leaf()) {
			continue
		}
		p := s.field(c)
		if !s.inRange(int64(*p)) {
			warns = append(warns, Warning{
				File: path, Key: s.key, Kind: WarnLimitIgnored,
				Msg: fmt.Sprintf("%s = %d is outside the range %s; ignored, the built-in value %d is kept", s.key, *p, s.rangeText(), s.def),
			})
			*p = s.def
			continue
		}
		c.limits.global[s.key] = *p
	}
	if md.IsDefined("policy", "default_command_timeout_seconds") {
		c.limits.global[policyTimeoutKey] = c.Policy.DefaultCommandTimeoutSeconds
	}
	return warns
}

// projectLimitSpec returns the spec for a key a project file may set.
// ok is false for any other key, ui.* included.
func projectLimitSpec(key string) (limitSpec, bool) {
	for _, s := range limitSpecs {
		if s.key == key && s.dir != globalOnly {
			return s, true
		}
	}
	return limitSpec{}, false
}

// mergeProjectLimitKey records one limit key of a project file in the project
// layer, after a range check. handled is false when keyStr is not a limit key a
// project file may set (ui.* keys fall through to the generic ignore warning).
// Nothing is applied here: ResolveLimits decides, with the trust state.
func mergeProjectLimitKey(cfg *Config, keyStr string, decoded map[string]any, path string) (warns []Warning, handled bool) {
	s, ok := projectLimitSpec(keyStr)
	if !ok {
		return nil, false
	}
	var val any
	if table, isTable := decoded[s.section()].(map[string]any); isTable {
		val = table[s.leaf()]
	}
	n, isInt := val.(int64)
	if !isInt {
		return []Warning{{
			File: path, Key: keyStr, Kind: WarnLimitIgnored,
			Msg: fmt.Sprintf("%s must be a whole number; ignored", keyStr),
		}}, true
	}
	if !s.inRange(n) {
		return []Warning{{
			File: path, Key: keyStr, Kind: WarnLimitIgnored,
			Msg: fmt.Sprintf("%s = %d is outside the range %s; ignored, the value from the layer below is kept", keyStr, n, s.rangeText()),
		}}, true
	}
	if cfg.limits.project == nil {
		cfg.limits.project = map[string]int{}
	}
	cfg.limits.project[keyStr] = int(n)
	return nil, true
}

// ResolveLimits sets the effective limits from the layers Load kept, for the
// given trust state, and returns the warnings that depend on that state. The
// caller passes whether the project's covered files are trusted (cmd/kirsch's
// resolveProject decides, as it does for policy.allow).
//
// Per key, a project value applies when its direction rule allows it: for a
// lower-is-tighter key when it is at or below the value from the layers beneath
// it, or when trusted; for compaction.* and provider.request_timeout_seconds only
// when trusted; ui.* never. A value that does not apply gets a warning naming the
// key. Then the two pairs are checked on the merged values. On a violation the
// offending layer is the highest layer that set either key of the pair; its keys
// of that pair are dropped, with a warning naming both keys, the next lower
// layer's values are kept, and the pair is checked again, so the result always
// satisfies the rule (the built-in values do).
//
// It rebuilds every value from the kept layers, so it can be called again with a
// different state and gives the same answer for the same state. A Config that did
// not come from Load is left unchanged and gets no warnings. Range warnings are
// not repeated here: Load returned them.
func (c *Config) ResolveLimits(trusted bool) []Warning {
	// The patch approval keys follow the same trust state and the same direction
	// idea; resolvePatch (patch.go) applies them and returns its warnings first.
	warns := c.resolvePatch(trusted)
	l := &c.limits
	if !l.loaded {
		return warns
	}
	g := make(map[string]int, len(l.global))
	for k, v := range l.global {
		g[k] = v
	}
	p := map[string]int{}

	for _, s := range limitSpecs {
		v, ok := l.project[s.key]
		if !ok {
			continue
		}
		below := s.def
		if gv, has := g[s.key]; has {
			below = gv
		}
		if trusted || (s.dir == lowerTighter && v <= below) {
			p[s.key] = v
			continue
		}
		msg := fmt.Sprintf("%s = %d is not applied: a project file may change it only after trust; run kirsch trust", s.key, v)
		if s.dir == lowerTighter {
			msg = fmt.Sprintf("%s = %d is not applied: a project file may lower it without trust but raise it above %d only after trust; run kirsch trust", s.key, v, below)
		}
		warns = append(warns, Warning{File: l.projectPath, Key: s.key, Kind: WarnLimitIgnored, Msg: msg})

	}

	val := func(key string) int {
		if v, ok := p[key]; ok {
			return v
		}
		if v, ok := g[key]; ok {
			return v
		}
		return limitDefault(key)
	}

	layers := []struct {
		vals map[string]int
		path string
		name string
	}{{p, l.projectPath, "project"}, {g, l.globalPath, "global"}}
	for _, pr := range limitPairs {
		for _, ly := range layers {
			a, b := val(pr.a), val(pr.b)
			if pr.ok(a, b) {
				break
			}
			var dropped []string
			for _, k := range []string{pr.a, pr.b} {
				if _, has := ly.vals[k]; has {
					dropped = append(dropped, k)
					delete(ly.vals, k)
				}
			}
			if len(dropped) == 0 {
				continue // this layer set neither key; look one layer lower
			}
			warns = append(warns, Warning{
				File: ly.path, Key: pr.a, Kind: WarnLimitIgnored,
				Msg: fmt.Sprintf("%s = %d and %s = %d break the rule that %s; the %s file's %s ignored and the values from the layer below are kept",
					pr.a, a, pr.b, b, pr.rule, ly.name, joinKeys(dropped)),
			})
		}
	}

	for _, s := range limitSpecs {
		if s.dir == globalOnly {
			*s.field(c) = valGlobalOnly(g, s)
			continue
		}
		*s.field(c) = val(s.key)
	}
	c.Policy.DefaultCommandTimeoutSeconds = val(policyTimeoutKey)
	return warns
}

// valGlobalOnly is the value of a global-only key: the global layer's, or the default.
func valGlobalOnly(g map[string]int, s limitSpec) int {
	if v, ok := g[s.key]; ok {
		return v
	}
	return s.def
}

// joinKeys words a list of key names for a warning: "a", "a and b".
func joinKeys(keys []string) string {
	if len(keys) == 1 {
		return keys[0] + " is"
	}
	return strings.Join(keys, " and ") + " are"
}
