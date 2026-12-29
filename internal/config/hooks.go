package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The four hook events (milestone 8.5, D3). A hook names exactly one.
const (
	HookEventSessionStart    = "session_start"
	HookEventPatchApplied    = "patch_applied"
	HookEventCommandFinished = "command_finished"
	HookEventSessionEnd      = "session_end"
)

// The two failure modes of a hook (D7). "warn" is the default.
const (
	HookOnErrorWarn  = "warn"
	HookOnErrorBlock = "block"
)

// Where a hook came from, the value of HookConfig.Source.
const (
	HookSourceGlobal  = "global"
	HookSourceProject = "project"
)

const (
	// DefaultHookTimeout is the timeout of a hook that sets none.
	DefaultHookTimeout = 5 * time.Second
	// MaxHookTimeout is the longest timeout a hook may ask for.
	MaxHookTimeout = 60 * time.Second

	// The caps of H15, applied to each file on its own.
	maxHooksPerFile        = 32
	maxHookNameBytes       = 64
	maxHookRunElements     = 64
	maxHookRunElementBytes = 4096
)

// hookEvents are the valid values of `event`, in the order the errors list them.
var hookEvents = []string{HookEventSessionStart, HookEventPatchApplied, HookEventCommandFinished, HookEventSessionEnd}

// hookKeys are the keys a [[hooks]] table may hold, in the order the errors list
// them and the order the loader checks them.
var hookKeys = []string{"name", "event", "run", "timeout", "on_error"}

// HookConfig is one [[hooks]] entry (milestone 8.5, D2). After a successful
// load every field holds an effective value: the defaults are applied, so Name,
// Timeout and OnError are never empty or zero.
type HookConfig struct {
	// Name labels the hook in logs and messages. A hook that sets none is called
	// hook-<n>, n being its 1-based place in the effective list.
	Name string `toml:"name"`
	// Event is one of the four HookEvent* values.
	Event string `toml:"event"`
	// Run is the argv, never a shell line. It is not empty and its first element
	// is not empty.
	Run []string `toml:"run"`
	// Timeout is how long the hook may run: above zero, at most MaxHookTimeout.
	Timeout time.Duration `toml:"timeout"`
	// OnError is HookOnErrorWarn or HookOnErrorBlock.
	OnError string `toml:"on_error"`

	// Source is HookSourceGlobal or HookSourceProject and File is the config file
	// the hook was read from. The loader sets both; no file can.
	Source string `toml:"-"`
	File   string `toml:"-"`
}

// HookList is the [[hooks]] array. It has its own UnmarshalTOML, the way
// ProviderConfig does, so that every table is checked by hand and every error
// names its place.
type HookList []HookConfig

// UnmarshalTOML decodes the value of the `hooks` key through parseHookList. It
// is called by BurntSushi/toml. The error is one line starting "hooks", which
// mergeFile's parse wrapper puts after the file name.
func (h *HookList) UnmarshalTOML(data any) error {
	list, err := parseHookList(data)
	if err != nil {
		return err
	}
	*h = list
	return nil
}

// parseHookList validates the decoded value of a `hooks` key and returns its
// entries, with timeout and on_error defaulted and Name left empty when unset
// (the default name depends on the place in the effective list, so
// ResolveHooks sets it). Source and File are not set here. It returns nil for an
// empty array.
//
// The error names the entry by its 0-based place and the key, in the texts of
// milestone 8.5 D2. A single [hooks] table (the old shape) and any other value
// that is not an array of tables are errors. A file holds at most maxHooksPerFile
// entries.
func parseHookList(data any) ([]HookConfig, error) {
	var tables []map[string]any
	switch v := data.(type) {
	case []map[string]any: // [[hooks]]
		tables = v
	case []any: // hooks = [ {...} ]; an element that is not a table is an error below
		for i, e := range v {
			t, ok := e.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("hooks[%d]: want a table ([[hooks]])", i)
			}
			tables = append(tables, t)
		}
	case map[string]any:
		return nil, fmt.Errorf("hooks: want an array of tables ([[hooks]]), not a single table")
	default:
		return nil, fmt.Errorf("hooks: want an array of tables ([[hooks]])")
	}
	if len(tables) > maxHooksPerFile {
		return nil, fmt.Errorf("hooks: %d entries; at most %d are allowed in one file", len(tables), maxHooksPerFile)
	}
	var out []HookConfig
	for i, t := range tables {
		h, err := parseHookTable(i, t)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// parseHookTable validates one [[hooks]] table, i being its 0-based place in the
// file. An unknown key is refused first, then the keys are checked in the order
// of hookKeys, so a table with two faults reports the same one every time.
func parseHookTable(i int, t map[string]any) (HookConfig, error) {
	for _, k := range slices.Sorted(maps.Keys(t)) {
		if !slices.Contains(hookKeys, k) {
			return HookConfig{}, fmt.Errorf("hooks[%d]: unknown key %q (allowed: %s)", i, k, strings.Join(hookKeys, ", "))
		}
	}
	h := HookConfig{Timeout: DefaultHookTimeout, OnError: HookOnErrorWarn}
	wantEvent := strings.Join(hookEvents, ", ")

	// name. An empty name counts as unset and takes the default.
	if v, ok := t["name"]; ok {
		s, isStr := v.(string)
		switch {
		case !isStr:
			return h, fmt.Errorf("hooks[%d].name must be a string", i)
		case len(s) > maxHookNameBytes:
			return h, fmt.Errorf("hooks[%d].name is %d bytes; at most %d are allowed", i, len(s), maxHookNameBytes)
		case !printableText(s):
			return h, fmt.Errorf("hooks[%d].name must be printable text with no control characters", i)
		}
		h.Name = s
	}

	// event
	v, ok := t["event"]
	if !ok {
		return h, fmt.Errorf("hooks[%d].event is required: want one of %s", i, wantEvent)
	}
	ev, isStr := v.(string)
	if !isStr {
		return h, fmt.Errorf("hooks[%d].event must be a string: want one of %s", i, wantEvent)
	}
	if !slices.Contains(hookEvents, ev) {
		return h, fmt.Errorf("hooks[%d].event = %q: want one of %s", i, ev, wantEvent)
	}
	h.Event = ev

	// run
	run, err := parseHookRun(i, t["run"])
	if err != nil {
		return h, err
	}
	h.Run = run

	// timeout. A number is refused: the unit has to be written.
	if v, ok := t["timeout"]; ok {
		s, isStr := v.(string)
		if !isStr {
			return h, fmt.Errorf("hooks[%d].timeout must be a string such as \"5s\"; a number is not accepted", i)
		}
		d, perr := time.ParseDuration(s)
		if perr != nil {
			return h, fmt.Errorf("hooks[%d].timeout = %q: not a duration; write it with a unit, such as \"5s\" or \"1m\"", i, s)
		}
		if d <= 0 || d > MaxHookTimeout {
			return h, fmt.Errorf("hooks[%d].timeout = %q: must be above 0 and at most 60s", i, s)
		}
		h.Timeout = d
	}

	// on_error
	if v, ok := t["on_error"]; ok {
		s, isStr := v.(string)
		if !isStr {
			return h, fmt.Errorf("hooks[%d].on_error must be a string: want %s or %s", i, HookOnErrorWarn, HookOnErrorBlock)
		}
		if s != HookOnErrorWarn && s != HookOnErrorBlock {
			return h, fmt.Errorf("hooks[%d].on_error = %q: want %s or %s", i, s, HookOnErrorWarn, HookOnErrorBlock)
		}
		h.OnError = s
	}
	return h, nil
}

// parseHookRun validates the decoded `run` value of hook i: present, a list of
// strings, not empty, at most maxHookRunElements elements, each at most
// maxHookRunElementBytes and free of NUL, and the first element not empty. A
// missing key, a value that is not a list, an empty list and a non-string
// element all give the one "required and must be a non-empty list of strings"
// line of D2. It returns a copy of the strings.
func parseHookRun(i int, v any) ([]string, error) {
	required := fmt.Errorf("hooks[%d].run is required and must be a non-empty list of strings", i)
	items, ok := v.([]any)
	if !ok || len(items) == 0 {
		return nil, required
	}
	if len(items) > maxHookRunElements {
		return nil, fmt.Errorf("hooks[%d].run has %d elements; at most %d are allowed", i, len(items), maxHookRunElements)
	}
	run := make([]string, 0, len(items))
	for j, it := range items {
		s, isStr := it.(string)
		switch {
		case !isStr:
			return nil, required
		case len(s) > maxHookRunElementBytes:
			return nil, fmt.Errorf("hooks[%d].run[%d] is %d bytes; at most %d are allowed", i, j, len(s), maxHookRunElementBytes)
		case strings.IndexByte(s, 0) >= 0:
			return nil, fmt.Errorf("hooks[%d].run[%d] must not contain a NUL byte", i, j)
		case j == 0 && s == "":
			return nil, fmt.Errorf("hooks[%d].run[0] must not be empty", i)
		}
		run = append(run, s)
	}
	return run, nil
}

// printableText reports whether s is valid UTF-8 made only of printable runes:
// letters, marks, numbers, punctuation, symbols and the ASCII space. A control
// character, a tab or newline, and a format or separator rune other than the
// ASCII space make it false. A hook's name is shown in the terminal, so it must
// not be able to move the cursor or recolour the screen.
func printableText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// cloneHooks returns a copy of list, each Run slice copied too, so a caller that
// changes the result cannot reach a layer or another list.
func cloneHooks(list []HookConfig) []HookConfig {
	if len(list) == 0 {
		return nil
	}
	out := make([]HookConfig, len(list))
	for i, h := range list {
		h.Run = slices.Clone(h.Run)
		out[i] = h
	}
	return out
}

// stampHooks returns a copy of list with Source and File set on every entry.
func stampHooks(list []HookConfig, source, file string) []HookConfig {
	out := cloneHooks(list)
	for i := range out {
		out[i].Source = source
		out[i].File = file
	}
	return out
}

// hookLayers is what Load keeps of each file's [[hooks]] so that ResolveHooks and
// HookEntries can answer for any trust state. It stays the zero value when no
// file holds a [[hooks]] entry (or a refused project list), so a config with no
// hooks is exactly what it was before hooks existed. No file sets it directly.
type hookLayers struct {
	// global is the global file's list, valid, stamped, names not yet defaulted.
	global []HookConfig
	// project is the project file's list when it was valid. It is recorded, and
	// applied only by ResolveHooks(true).
	project []HookConfig
	// projectPath is the project file's path, set when the file held a `hooks` key.
	projectPath string
	// projectRefused is the reason the project file's whole list was refused, or
	// "" (H1). When set, project is nil.
	projectRefused string
}

// empty reports whether no layer holds anything.
func (l hookLayers) empty() bool {
	return len(l.global) == 0 && len(l.project) == 0 && l.projectRefused == ""
}

// noteGlobalHooks records the list mergeFile just decoded into c.Hooks as the
// global layer and stamps Source and File on it. It does nothing when the file
// set no hook.
func (c *Config) noteGlobalHooks(path string) {
	if len(c.Hooks) == 0 {
		return
	}
	c.hooks.global = stampHooks(c.Hooks, HookSourceGlobal, path)
	c.Hooks = HookList(cloneHooks(c.hooks.global))
}

// mergeProjectHooks records the project file's `hooks` value in the project
// layer and applies it to nothing (D2). A valid list returns one warning saying
// how many entries are recorded and not applied. A list that does not validate is
// refused whole: the start goes on, nothing of it is kept, and the returned
// warning names the problem (H1). An empty array records nothing and warns of
// nothing.
func mergeProjectHooks(cfg *Config, val any, path string) []Warning {
	list, err := parseHookList(val)
	if err != nil {
		cfg.hooks.projectPath = path
		cfg.hooks.projectRefused = err.Error()
		cfg.hooks.project = nil
		return []Warning{{
			File: path, Key: "hooks", Kind: WarnHookIgnored,
			Msg: "every [[hooks]] entry in this file is ignored: " + err.Error(),
		}}
	}
	if len(list) == 0 {
		return nil
	}
	cfg.hooks.projectPath = path
	cfg.hooks.project = stampHooks(list, HookSourceProject, path)
	// One notice that does not depend on trust: Load drops the untrusted-pass
	// warning of ResolveHooks, and nothing runs a project hook yet, so without this
	// a valid project list would leave no trace in `kirsch doctor`.
	noun := "entries are"
	if len(list) == 1 {
		noun = "entry is"
	}
	return []Warning{{
		File: path, Key: "hooks", Kind: WarnHookIgnored,
		Msg: fmt.Sprintf("%d [[hooks]] %s recorded and not applied", len(list), noun),
	}}
}

// ResolveHooks sets Config.Hooks to the effective list for the given trust state
// and returns the warnings that depend on that state. The effective list is the
// global file's hooks in file order, followed, only when trusted is true, by the
// project file's, each in file order (H2). A hook that set no name gets hook-<n>,
// n being its 1-based place in that list.
//
// Load calls it with false, which fails closed, as it does for ResolveLimits: a
// project hook is applied by nothing until the caller passes the real trust state.
// The warning, for a valid project list that is not applied, says so; an invalid
// project list was already reported by Load as a WarnHookIgnored warning.
//
// It rebuilds the list from the layers, so it can be called again with another
// state. A Config with no hook layers (one that holds no [[hooks]], or was built
// by hand) is left unchanged.
func (c *Config) ResolveHooks(trusted bool) []Warning {
	l := &c.hooks
	if l.empty() {
		return nil
	}
	var warns []Warning
	list := cloneHooks(l.global)
	if trusted {
		list = append(list, cloneHooks(l.project)...)
	} else if n := len(l.project); n > 0 {
		noun := "entries are"
		if n == 1 {
			noun = "entry is"
		}
		warns = append(warns, Warning{
			File: l.projectPath, Key: "hooks", Kind: WarnHookIgnored,
			Msg: fmt.Sprintf("%d [[hooks]] %s not applied: a project file's hooks run only after trust; run kirsch trust", n, noun),
		})
	}
	nameHooks(list)
	c.Hooks = HookList(list)
	return warns
}

// nameHooks gives each unnamed hook of list its default name, hook-<n>.
func nameHooks(list []HookConfig) {
	for i := range list {
		if list[i].Name == "" {
			list[i].Name = fmt.Sprintf("hook-%d", i+1)
		}
	}
}

// HookEntry is one configured hook with what decides whether it runs.
type HookEntry struct {
	// Hook is the entry, with defaults applied and Source and File set. For a
	// project list that was refused whole it holds only Source and File.
	Hook HookConfig
	// Taken is true for a global hook, and for a project hook when the caller
	// passed trusted. A hook that is not taken runs nowhere.
	Taken bool
	// Reason is "" for a taken hook, "not trusted" for a valid project hook that
	// is not taken, and the validation problem for a refused project list.
	Reason string
}

// HookEntryNotTrusted is the Reason of a valid project hook that is not taken
// because the project's files are not trusted.
const HookEntryNotTrusted = "not trusted"

// HookEntries returns every configured hook in effective order: the global
// file's, then the project file's, each in file order. It lists a project hook
// whether or not it is taken, so doctor and the /hooks view can show a hook that
// trust keeps from running. A project list refused whole is one entry with Taken
// false, the file named and the problem as Reason, since its hooks never parsed.
//
// Names are filled the way ResolveHooks does, counting the project hooks after
// the global ones even when they are not taken. It only reads; it starts nothing.
// A Config with no hook layers returns its Hooks, each taken.
func (c Config) HookEntries(trusted bool) []HookEntry {
	l := c.hooks
	if l.empty() {
		var out []HookEntry
		for _, h := range cloneHooks(c.Hooks) {
			out = append(out, HookEntry{Hook: h, Taken: true})
		}
		return out
	}
	all := append(cloneHooks(l.global), cloneHooks(l.project)...)
	nameHooks(all)
	var out []HookEntry
	for i, h := range all {
		e := HookEntry{Hook: h, Taken: true}
		if i >= len(l.global) && !trusted {
			e.Taken = false
			e.Reason = HookEntryNotTrusted
		}
		out = append(out, e)
	}
	if l.projectRefused != "" {
		out = append(out, HookEntry{
			Hook:   HookConfig{Source: HookSourceProject, File: l.projectPath},
			Reason: l.projectRefused,
		})
	}
	return out
}
