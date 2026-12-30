// Package config loads Kirsch's TOML configuration.
//
// Two rules shape this package. Nothing here reads $HOME or any other part of
// the environment: the caller resolves paths and passes them in, so a test can
// exercise every precedence layer without touching the real user's files. And
// no secret is ever accepted from a config file — see checkSecrets.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/policy"
	"github.com/djm56/kirsch/internal/provider"
)

// Config is the full v0.1 configuration. Blocks that nothing consumes until
// M3/M4 are still parsed and validated here: a key that silently does nothing
// is worse than one that does not exist.
type Config struct {
	Provider   ProviderConfig   `toml:"provider"`
	Models     ModelsConfig     `toml:"models"`
	Policy     PolicyConfig     `toml:"policy"`
	Context    ContextConfig    `toml:"context"`
	Session    SessionConfig    `toml:"session"`
	UI         UIConfig         `toml:"ui"`
	Telemetry  TelemetryConfig  `toml:"telemetry"`
	Agent      AgentConfig      `toml:"agent"`
	Compaction CompactionConfig `toml:"compaction"`
	Tools      ToolsConfig      `toml:"tools"`
	Verify     VerifyConfig     `toml:"verify"`

	// Hooks is the effective [[hooks]] list (hooks.go): the global file's hooks,
	// and the project file's only after ResolveHooks(true). Load leaves it at the
	// global list, so a project hook is applied by nothing until the caller passes
	// the trust state. It is nil when no file sets a hook.
	Hooks HookList `toml:"hooks"`

	// hooks are the layers behind Hooks, kept so that ResolveHooks and HookEntries
	// can answer for any trust state. It is the zero value when no file sets a
	// hook. No file sets it.
	hooks hookLayers

	// limits are the layers behind the fifteen tunable limits (limits.go). They
	// let ResolveLimits rebuild the effective values once the caller knows the
	// trust state. No file sets it.
	limits limitLayers

	// patch are the layers behind the patch approval keys (patch.go), kept for the
	// same reason as limits. No file sets it.
	patch patchLayers

	// ProjectConfigSHA256 is the SHA-256, in lower-case hex, of the exact bytes
	// of the project config file. mergeProjectFile sets it only when that file
	// holds at least one accepted policy.allow entry; it is empty otherwise.
	// Nothing in the trust check reads it: trust is decided from the manifest of
	// every covered file, built from ProjectConfigData (amendment 116 and
	// cmd/kirsch/trust.go). It is kept for tests and is not a trust input; do not
	// wire trust to it. No file sets it.
	ProjectConfigSHA256 string `toml:"-"`

	// ProjectConfigData is the exact bytes of the project config file that
	// mergeProjectFile read and parsed, or nil when there is no such file or it
	// was refused (a symlink or a file that is not regular). Unlike
	// ProjectConfigSHA256 it is set whenever the file was accepted, whether or not
	// it holds allow entries, because trust covers the whole file (amendment 116).
	// The trust code hashes these bytes, so what is trusted is what was parsed. No
	// file sets it.
	ProjectConfigData []byte `toml:"-"`
}

// ProviderConfig selects the active endpoint and configures every endpoint.
// It is decoded by hand (see UnmarshalTOML) because TOML puts `default` and the
// endpoint tables side by side under [provider].
type ProviderConfig struct {
	Default   string
	Endpoints map[string]EndpointConfig
	unknown   []string // endpoint keys this version does not recognise; reported as warnings
	// RetryAttempts is provider.retry_attempts and RequestTimeoutSeconds is
	// provider.request_timeout_seconds (amendment 115 (3)). Both are effective
	// values; see ResolveLimits.
	RetryAttempts         int
	RequestTimeoutSeconds int
	// defaultSet is true when the global file (UnmarshalTOML) or ApplyFlags
	// supplied Default, as opposed to the built-in value. Load warns about a
	// conflict with [models].main only when it is true.
	defaultSet bool
	// Offline is provider.offline or the --offline flag (m7-d6). When true,
	// Kirsch calls only loopback endpoints; app.Offline* enforces it. It is
	// global only: mergeProjectFile ignores provider.offline with a warning,
	// because a repository must not choose where a turn goes. A flag can only
	// turn it on.
	Offline bool
	// Quotas maps an endpoint name to its [[provider.<name>.quota]] list (m7-d9),
	// in file order. It sits here and not on EndpointConfig so that EndpointConfig
	// stays a comparable value. An endpoint with no quota has no entry. Kirsch only
	// shows quotas (the status bar gauge, /status, kirsch usage); it never refuses a
	// request because one is reached. Global only: a project file's quota is ignored
	// with a warning. Read it through QuotasFor.
	Quotas map[string][]Quota
}

// QuotasFor returns the quotas of endpoint name, in file order, or nil.
func (p ProviderConfig) QuotasFor(name string) []Quota {
	return p.Quotas[name]
}

// ModelsConfig holds the [models] table: an endpoint name per role (ADR 0010).
// Each value is a key of Provider.Endpoints. It is global only:
// mergeProjectFile does not apply it, because a project file may not choose
// which endpoint a turn goes to (ADR 0008).
type ModelsConfig struct {
	// Main names the main endpoint. Config.MainEndpoint returns it, or
	// Provider.Default when it is empty, and the app sends turns to that
	// endpoint.
	Main string `toml:"main"`
	// Compact names the endpoint assigned to the compact role. Validate checks
	// that it exists and Config.Roles copies it, and `kirsch models` lists it.
	// App.resolveCompaction sends a compaction's summary request to it, or to
	// the main endpoint in effect when it is empty, when it cannot be used or
	// when the request does not fit its model's window.
	Compact string `toml:"compact"`
	// Quick names the endpoint assigned to the quick role. Validate checks that
	// it exists and Config.Roles copies it, and `kirsch models` lists it. No
	// request's endpoint is chosen by the quick role.
	Quick string `toml:"quick"`
	// Fallback is a list of endpoint names. Validate checks that each exists,
	// is not repeated and is not the main endpoint, and Config.Roles copies it,
	// and `kirsch models` lists it. App.resolveFallback builds the first entry
	// whose key resolves and whose provider builds as the endpoint a request is
	// re-sent to when the main endpoint fails.
	Fallback []string `toml:"fallback"`
}

// EndpointConfig is one configured endpoint (ADR 0008, ADR 0011).
// A user-defined endpoint must set base_url, auth and model, and api_key_env
// unless auth is "none"; api defaults to "anthropic-messages", thinking to
// "off", prompt_caching to false and discover to false.
type EndpointConfig struct {
	API           string // wire format: "anthropic-messages" (also when empty) or "openai-chat"; read it through APIName
	BaseURL       string // https, or http on a literal loopback host only
	Auth          string // "x-api-key", "bearer" or "none" (no key, no auth header)
	APIKeyEnv     string // the NAME of the variable holding the key, never the key; optional and ignored when Auth is "none"
	Model         string
	PromptCaching bool
	Thinking      string // off | low | medium | high
	Discover      bool   // list the endpoint's models from GET /v1/models; openai-chat only
}

// Quota window names, the values of provider.<name>.quota.window.
const (
	QuotaWindow5h    = "5h"    // rolling five hours
	QuotaWindow7d    = "7d"    // rolling seven days
	QuotaWindowMonth = "month" // the calendar month, from local midnight on the 1st
)

// Quota unit names, the values of provider.<name>.quota.unit.
const (
	QuotaUnitTokens   = "tokens"   // input + output + cache read + cache write
	QuotaUnitRequests = "requests" // model calls that completed and reported usage, compaction summaries included
)

// Quota is one [[provider.<name>.quota]] entry: a cap of Limit Unit per Window.
type Quota struct {
	Window string // QuotaWindow5h, QuotaWindow7d or QuotaWindowMonth
	Unit   string // QuotaUnitTokens or QuotaUnitRequests
	Limit  int64  // the cap; always above zero once validated
}

// validateQuotas checks the quota list of endpoint name: every window and unit is
// a known value, every limit is above zero, and no window and unit pair repeats.
// It is used by the decoder (so a bad file fails to load) and by Validate (so a
// hand-built Config is held to the same rule).
func validateQuotas(name string, qs []Quota) error {
	seen := make(map[Quota]bool, len(qs))
	for i, q := range qs {
		switch q.Window {
		case QuotaWindow5h, QuotaWindow7d, QuotaWindowMonth:
		default:
			return fmt.Errorf("provider.%s.quota[%d].window = %q; want one of 5h, 7d, month", name, i, q.Window)
		}
		switch q.Unit {
		case QuotaUnitTokens, QuotaUnitRequests:
		default:
			return fmt.Errorf("provider.%s.quota[%d].unit = %q; want tokens or requests", name, i, q.Unit)
		}
		if q.Limit <= 0 {
			return fmt.Errorf("provider.%s.quota[%d].limit = %d; want a number above zero", name, i, q.Limit)
		}
		key := Quota{Window: q.Window, Unit: q.Unit}
		if seen[key] {
			return fmt.Errorf("provider.%s.quota[%d]; window %q and unit %q are set twice", name, i, q.Window, q.Unit)
		}
		seen[key] = true
	}
	return nil
}

// decodeQuotas turns the decoded value of provider.<name>.quota (an array of
// tables) into a validated Quota list. A missing field, a value of the wrong
// type or an unknown field is an error.
func decodeQuotas(name string, val any) ([]Quota, error) {
	var tables []map[string]any
	switch v := val.(type) {
	case []map[string]any:
		tables = v
	case []any:
		for _, e := range v {
			t, ok := e.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("provider.%s.quota must be an array of tables ([[provider.%s.quota]])", name, name)
			}
			tables = append(tables, t)
		}
	default:
		return nil, fmt.Errorf("provider.%s.quota must be an array of tables ([[provider.%s.quota]])", name, name)
	}
	out := make([]Quota, 0, len(tables))
	for i, t := range tables {
		var q Quota
		for _, k := range slices.Sorted(maps.Keys(t)) {
			switch k {
			case "window", "unit":
				s, ok := t[k].(string)
				if !ok {
					return nil, fmt.Errorf("provider.%s.quota[%d].%s must be a string", name, i, k)
				}
				if k == "window" {
					q.Window = s
				} else {
					q.Unit = s
				}
			case "limit":
				n, ok := t[k].(int64)
				if !ok {
					return nil, fmt.Errorf("provider.%s.quota[%d].limit must be a whole number", name, i)
				}
				q.Limit = n
			default:
				return nil, fmt.Errorf("provider.%s.quota[%d].%s is not a quota key; want window, unit or limit", name, i, k)
			}
		}
		out = append(out, q)
	}
	if err := validateQuotas(name, out); err != nil {
		return nil, err
	}
	return out, nil
}

// AuthNone is the Auth value for an endpoint that needs no API key: no key is
// looked up and no auth header is sent.
const AuthNone = "none"

// NeedsKey reports whether the endpoint must have an API key to be used. It is
// false only for auth = "none". Every place that treats a missing key as an
// error asks this first.
func (e EndpointConfig) NeedsKey() bool {
	return e.Auth != AuthNone
}

// APIName returns the endpoint's wire format: API, or "anthropic-messages" when
// API is empty. It is the one place the default is applied, so a Config built
// by hand without an API behaves like one loaded from a file without the key.
func (e EndpointConfig) APIName() string {
	if e.API == "" {
		return provider.APIAnthropicMessages
	}
	return e.API
}

// PolicyConfig governs approvals and command execution.
type PolicyConfig struct {
	DefaultCommandTimeoutSeconds int `toml:"default_command_timeout_seconds"`
	// RequireApprovalForPatches is the old patch switch, kept as an alias of
	// PatchApproval: true and false both map to the level "ask", and false adds a
	// warning, because the key never turned approval off (amendment 119). Nothing
	// reads it to decide a patch; read PatchApproval.
	RequireApprovalForPatches  bool     `toml:"require_approval_for_patches"`
	RequireApprovalForCommands bool     `toml:"require_approval_for_commands"`
	AllowSessionScopedGrants   bool     `toml:"allow_session_scoped_grants"`
	EnvPassthrough             []string `toml:"env_passthrough"`

	// PatchApproval is the patch approval level: "ask", "edits", "files" or "all".
	// After Load and ResolveLimits it holds the effective value, always one of the
	// four; an empty value (a hand-built Config) reads as "ask". See patch.go.
	PatchApproval string `toml:"patch_approval"`
	// PatchAutoPaths are the globs where automatic approval applies. Empty means
	// the whole workspace. After ResolveLimits it holds the effective list.
	PatchAutoPaths []string `toml:"patch_auto_paths"`
	// PatchAskPaths are globs that always ask, whatever the level. The built-in
	// build and CI list (policy.DefaultPatchAskPaths) is always in force besides
	// them; these entries are added to it. After ResolveLimits it holds the
	// effective list, the project's entries included.
	PatchAskPaths []string `toml:"patch_ask_paths"`
	// PatchAutoMaxLines is the most changed lines a patch may hold and still be
	// approved automatically. Default 200, range 1-10000.
	PatchAutoMaxLines int `toml:"patch_auto_max_lines"`

	// Allow lists extra command allowlist entries from the global file, in the
	// form policy.ParseAllow reads. mergeFile drops each entry ParseAllow
	// refuses and warns, so every entry here parses.
	Allow []string `toml:"allow"`

	// ProjectAllow lists the accepted policy.allow entries of the project file,
	// in canonical form. mergeProjectFile never merges them into Allow: they
	// apply only when the project file's content is trusted, and the trust check
	// reads the environment, which this package does not. Set only from the
	// project file.
	ProjectAllow []string `toml:"-"`

	// ProjectAllowTrusted is set by the caller, never by this package or a
	// file: true means the caller found the manifest of the project's covered
	// files (the config, commands and agent profiles) equal to the one recorded
	// as trusted for this workspace (see resolveProject in cmd/kirsch), so
	// ProjectAllow applies.
	ProjectAllowTrusted bool `toml:"-"`

	// Deny lists command deny entries, in the form policy.ParseDeny reads. It
	// holds the global file's entries and then the project file's: a deny rule can
	// only tighten, so a project entry applies without trust. mergeFile and
	// mergeProjectFile drop each entry ParseDeny refuses and warn, so every entry
	// here parses.
	Deny []string `toml:"deny"`
}

// DenyEntries returns the deny entries the policy is built from: every entry of
// Deny, global then project. Every entry parses, so a refusal from ParseDeny
// here cannot happen for a config that came from Load; a hand-built Config may
// still carry one, and it is dropped.
func (p PolicyConfig) DenyEntries() []policy.DenyEntry {
	entries, _ := policy.ParseDeny(p.Deny)
	return entries
}

// AllowEntries returns the entries the policy is built from: Allow, then
// ProjectAllow only when ProjectAllowTrusted is set. Every entry in either list
// parses, so a refusal from ParseAllow here cannot happen for a config that
// came from Load; a hand-built Config may still carry one, and it is dropped.
func (p PolicyConfig) AllowEntries() []policy.AllowEntry {
	raw := append([]string(nil), p.Allow...)
	if p.ProjectAllowTrusted {
		raw = append(raw, p.ProjectAllow...)
	}
	entries, _ := policy.ParseAllow(raw)
	return entries
}

// ContextConfig governs project-context injection (consumed from M3).
type ContextConfig struct {
	ProjectFiles           []string `toml:"project_files"`
	MaxProjectContextBytes int      `toml:"max_project_context_bytes"`
}

// SessionConfig governs the session store (consumed from M4).
type SessionConfig struct {
	StorageDir string `toml:"storage_dir"`
	AutoResume bool   `toml:"auto_resume"`
	// MaxCostUSD is the session cost cap in US dollars. Zero means no cap.
	// It is global only: mergeProjectFile never reads it, because a repository
	// is untrusted input and must not be able to set what a session may spend.
	// Validate rejects a negative, NaN or infinite value.
	MaxCostUSD float64 `toml:"max_cost_usd"`
}

// UIConfig governs how the TUI draws. It is global only: mergeProjectFile
// never reads it, because a reading preference is personal and a repository is
// untrusted input.
type UIConfig struct {
	// RenderMarkdown draws a finished assistant reply as markdown. Default true.
	RenderMarkdown bool `toml:"render_markdown"`
	// PasteWarnKiB is the paste size in KiB above which the user is asked first.
	// Default 8, range 1-1024. Global only.
	PasteWarnKiB int `toml:"paste_warn_kib"`
	// PreviewLines is the lines shown in a tool card preview. Default 10, range
	// 3-100. Global only.
	PreviewLines int `toml:"preview_lines"`
}

// TelemetryConfig governs the debug log.
type TelemetryConfig struct {
	DebugLog bool `toml:"debug_log"`
}

// Defaults returns the built-in configuration — the first precedence layer.
// Every key has one, which is why a missing config file is not an error.
func Defaults() Config {
	return Config{
		Provider: ProviderConfig{
			Default: "opencode",
			Endpoints: map[string]EndpointConfig{
				"opencode": {
					API:     provider.APIAnthropicMessages,
					BaseURL: "https://opencode.ai/inference/go/anthropic/v1", Auth: "x-api-key",
					APIKeyEnv: "OPENCODE_API_KEY", // #nosec G101 -- variable name, not a secret
					Model:     "minimax-m3", PromptCaching: true, Thinking: "off",
				},
				"anthropic": {
					API:     provider.APIAnthropicMessages,
					BaseURL: "https://api.anthropic.com/v1", Auth: "x-api-key",
					APIKeyEnv: "ANTHROPIC_API_KEY", // #nosec G101 -- variable name, not a secret
					Model:     "claude-sonnet-5-5", PromptCaching: true, Thinking: "off",
				},
			},
			RetryAttempts:         3,
			RequestTimeoutSeconds: 600,
		},
		Policy: PolicyConfig{
			DefaultCommandTimeoutSeconds: defaultCommandTimeoutSeconds,
			RequireApprovalForPatches:    true,
			RequireApprovalForCommands:   true,
			AllowSessionScopedGrants:     true,
			EnvPassthrough:               []string{},
			PatchApproval:                "ask",
			PatchAutoMaxLines:            policy.DefaultPatchAutoMaxLines,
		},
		Context: ContextConfig{
			ProjectFiles:           []string{"AGENTS.md", "CLAUDE.md"},
			MaxProjectContextBytes: 32768,
		},
		Session: SessionConfig{
			StorageDir: "~/.local/share/kirsch/sessions",
			AutoResume: true,
		},
		UI:        UIConfig{RenderMarkdown: true, PasteWarnKiB: 8, PreviewLines: 10},
		Telemetry: TelemetryConfig{DebugLog: false},
		Agent:     AgentConfig{MaxToolRounds: 25, UnknownToolRetries: 2, LoopThreshold: 3},
		Compaction: CompactionConfig{
			TriggerPercent: 75, KeepRecentTurns: 4, MinTurns: 6,
		},
		Tools: ToolsConfig{
			CommandOutputKiB: 200, MaxCommandTimeoutSeconds: 300, ReadFileDefaultLines: 500,
			SearchMaxResults: 50, ListMaxEntries: 1000,
		},
	}
}

// Options is what Load needs. Paths are supplied by the caller; the loader
// never consults the environment, so tests are hermetic.
type Options struct {
	GlobalPath  string  // may be empty or missing
	ProjectPath string  // may be empty or missing
	Flags       *Config // overlaid by ApplyFlags; a flag provider.default does not displace [models].main
	HomeDir     string  // for ~ expansion; empty disables it
}

// WarningKind categorizes configuration warnings.
type WarningKind int

const (
	WarnUnknownKey WarningKind = iota
	WarnProjectIgnored
	// WarnModelsMainOverridesDefault: [models].main is set, [provider].default
	// was supplied by the global file or a flag rather than the built-in value,
	// and the two name different endpoints.
	WarnModelsMainOverridesDefault
	// WarnAllowRefused: a policy.allow or policy.deny entry was refused (see
	// policy.ParseAllow and policy.ParseDeny) and dropped. Key says which list;
	// Msg names the entry and the reason.
	WarnAllowRefused
	// WarnProjectFileIgnored: the whole project config file was ignored because
	// it, or the folder holding it, is a symlink, or it is not a regular file.
	// Msg gives the reason. Every key in it is lost, tightening keys included, so
	// the caller shows this one loudly (amendment 116, operator decision of
	// 2026-12-15).
	WarnProjectFileIgnored
	// WarnLimitIgnored: a value of one of the tunable limits (limits.go) was not
	// applied: out of its range, a project value that needs trust, a project value
	// of the wrong type, or a value that broke a cross-key pair. Key names the key
	// and Msg says why, with the range or both keys where they matter.
	WarnLimitIgnored
	// WarnPatchIgnored: a value of one of the patch approval keys (patch.go) was
	// not applied: not one of the allowed values, out of range, an unusable glob,
	// a project value that needs trust, or the old require_approval_for_patches =
	// false, which maps to "ask". Key names the key and Msg says why.
	WarnPatchIgnored
	// WarnEndpointKeyIgnored: an endpoint with api = "openai-chat" sets thinking
	// to something other than "off", or prompt_caching = true. The chat adapter
	// sends neither, so the key has no effect. Key names the key, as
	// "provider.<endpoint>.<key>", and Msg says so.
	WarnEndpointKeyIgnored
	// WarnHookIgnored: a project file's [[hooks]] list did not validate, so every
	// hook in the file is ignored and the start goes on (hooks.go, H1). Msg names
	// the problem. Key is "hooks". This kind means the refusal and nothing else.
	WarnHookIgnored
	// WarnHookNotTrusted: a valid project [[hooks]] list is not applied because the
	// project's covered files are not trusted. ResolveHooks(false) returns it; Load
	// and buildApp do not show it (the not-trusted start notice names the hooks), so
	// no production code reads this kind: it is returned for callers that want the
	// warning (tests and a future caller) and is dropped by buildApp.
	// Key is "hooks". Added after WarnHookIgnored so no earlier value moves.
	WarnHookNotTrusted
	// WarnVerifyIgnored: the global file's [verify] test_command did not validate,
	// so no test command is configured and the start goes on (the rules are in
	// checkVerifyCommand). Key is "verify.test_command" and Msg says what was
	// wrong, never repeating the value. Added after WarnHookNotTrusted so no
	// earlier value moves.
	WarnVerifyIgnored
)

// Warning is a non-fatal configuration problem. Unknown keys produce these;
// they never fail startup, because a config written for a newer Kirsch must
// still boot an older one.
type Warning struct {
	File string
	Key  string
	Msg  string
	Kind WarningKind
}

func (w Warning) String() string {
	switch w.Kind {
	case WarnProjectIgnored:
		if w.Msg != "" {
			return fmt.Sprintf("%s: %s", w.File, w.Msg)
		}
		return fmt.Sprintf("%s: key %q ignored (a project config may set only [context].project_files, policy.allow and tightening [policy] values, and the tunable limits other than [ui])", w.File, w.Key)
	case WarnModelsMainOverridesDefault, WarnAllowRefused, WarnProjectFileIgnored, WarnLimitIgnored, WarnPatchIgnored, WarnHookIgnored, WarnHookNotTrusted, WarnVerifyIgnored:
		return fmt.Sprintf("%s: %s", w.File, w.Msg)
	case WarnEndpointKeyIgnored:
		// The check runs on the merged config, so there may be no single file to
		// name; leave the prefix off rather than print a bare ": ".
		if w.File == "" {
			return w.Msg
		}
		return fmt.Sprintf("%s: %s", w.File, w.Msg)
	case WarnUnknownKey:
		if w.Key != "" {
			return fmt.Sprintf("%s: unknown key %q (ignored)", w.File, w.Key)
		}
		return fmt.Sprintf("%s: %s", w.File, w.Msg)
	}
	return fmt.Sprintf("%s: %s", w.File, w.Msg)
}

// secretKeyRe matches key names that must never carry a value in a config
// file. plan §5.
var secretKeyRe = regexp.MustCompile(`(?i)(api_?key|token|secret|password)`)

// exemptKeys are names that match secretKeyRe but hold a variable *name*
// rather than a value. The distinction is the whole point: api_key_env says
// where to find the key, which is safe to commit; api_key would be the key.
var exemptKeys = map[string]bool{
	"api_key_env": true,
}

// UnmarshalTOML decodes [provider] with per-field merge. It is called by
// BurntSushi/toml with the decoded [provider] table as a map[string]any.
func (p *ProviderConfig) UnmarshalTOML(data any) error {
	m, ok := data.(map[string]any)
	if !ok {
		return fmt.Errorf("provider must be a table")
	}

	// Iterate top-level keys in sorted order for determinism
	sortedKeys := slices.Sorted(maps.Keys(m))
	for _, key := range sortedKeys {
		val := m[key]
		if key == "default" {
			// default is a string at the top level
			if s, ok := val.(string); ok {
				p.Default = s
				p.defaultSet = true
			} else {
				return fmt.Errorf("provider.default must be a string")
			}
			continue
		}
		// offline is a boolean at the top level; it must not fall through to the
		// unknown-key branch below.
		if key == "offline" {
			b, isBool := val.(bool)
			if !isBool {
				if _, isTable := val.(map[string]any); isTable {
					return fmt.Errorf("provider.offline is a setting, not an endpoint name; it must be true or false")
				}
				return fmt.Errorf("provider.offline must be true or false")
			}
			p.Offline = b
			continue
		}
		// The two limits under [provider]. They are stored as decoded; the range
		// check and the layer rules are applied by the caller (limits.go).
		if key == "retry_attempts" || key == "request_timeout_seconds" {
			n, isInt := val.(int64)
			if !isInt {
				return fmt.Errorf("provider.%s must be a whole number", key)
			}
			dst := &p.RetryAttempts
			if key != "retry_attempts" {
				dst = &p.RequestTimeoutSeconds
			}
			*dst = int(n)
			continue
		}

		// Every other key is an endpoint table
		endptTable, ok := val.(map[string]any)
		if !ok {
			// Non-table values are unknown keys; record them
			p.unknown = append(p.unknown, "provider."+key)
			continue
		}

		// Initialize endpoints map if nil
		if p.Endpoints == nil {
			p.Endpoints = make(map[string]EndpointConfig)
		}

		// Get existing endpoint, or start new user-defined endpoint with thinking defaulting to "off"
		endpt, exists := p.Endpoints[key]
		if !exists {
			endpt = EndpointConfig{Thinking: "off"}
		}

		// Merge field by field, in sorted order for determinism
		sortedFields := slices.Sorted(maps.Keys(endptTable))
		for _, fkey := range sortedFields {
			fval := endptTable[fkey]
			switch fkey {
			case "base_url":
				if s, ok := fval.(string); ok {
					endpt.BaseURL = s
				} else {
					return fmt.Errorf("provider.%s.base_url must be a string", key)
				}
			case "api":
				// Stored as written; whether it names an adapter is checked by
				// Validate, and APIName supplies the default.
				if s, ok := fval.(string); ok {
					endpt.API = s
				} else {
					return fmt.Errorf("provider.%s.api must be a string", key)
				}
			case "auth":
				if s, ok := fval.(string); ok {
					endpt.Auth = s
				} else {
					return fmt.Errorf("provider.%s.auth must be a string", key)
				}
			case "api_key_env":
				if s, ok := fval.(string); ok {
					endpt.APIKeyEnv = s
				} else {
					return fmt.Errorf("provider.%s.api_key_env must be a string", key)
				}
			case "model":
				if s, ok := fval.(string); ok {
					endpt.Model = s
				} else {
					return fmt.Errorf("provider.%s.model must be a string", key)
				}
			case "prompt_caching":
				if b, ok := fval.(bool); ok {
					endpt.PromptCaching = b
				} else {
					return fmt.Errorf("provider.%s.prompt_caching must be a bool", key)
				}
			case "discover":
				if b, ok := fval.(bool); ok {
					endpt.Discover = b
				} else {
					return fmt.Errorf("provider.%s.discover must be a bool", key)
				}
			case "thinking":
				if s, ok := fval.(string); ok {
					endpt.Thinking = s
				} else {
					return fmt.Errorf("provider.%s.thinking must be a string", key)
				}
			case "quota":
				// An array of tables; a later file's list replaces an earlier one.
				qs, err := decodeQuotas(key, fval)
				if err != nil {
					return err
				}
				if p.Quotas == nil {
					p.Quotas = make(map[string][]Quota)
				}
				p.Quotas[key] = qs
			default:
				// Unknown fields in endpoint
				p.unknown = append(p.unknown, fmt.Sprintf("provider.%s.%s", key, fkey))
			}
		}

		p.Endpoints[key] = endpt
	}

	return nil
}

// Load resolves the four precedence layers: defaults → global → project →
// flags, merged per key.
func Load(o Options) (Config, []Warning, error) {
	cfg := Defaults()
	cfg.limits.loaded = true
	cfg.patch.loaded = true
	cfg.patch.global = defaultPatchValues()
	var warns []Warning

	if o.GlobalPath != "" {
		w, err := mergeFile(&cfg, o.GlobalPath)
		warns = append(warns, w...)
		if err != nil {
			return cfg, warns, err
		}
	}

	if o.ProjectPath != "" {
		w, err := mergeProjectFile(&cfg, o.ProjectPath)
		warns = append(warns, w...)
		if err != nil {
			return cfg, warns, err
		}
	}

	if o.Flags != nil {
		ApplyFlags(&cfg, o.Flags)
	}
	// Fail closed: until the caller knows the project is trusted, nothing from the
	// project file that needs trust applies. The caller runs ResolveLimits with the
	// real trust state; the warnings of this untrusted pass are dropped, because
	// they would be wrong for a trusted project and that call returns them.
	_ = cfg.ResolveLimits(false)
	// The same for hooks: a project hook is applied by nothing until the caller
	// passes the real trust state to ResolveHooks. The warning of this pass
	// (WarnHookNotTrusted) is dropped for the reason given above: it would be wrong
	// for a trusted project.
	_ = cfg.ResolveHooks(false)
	if cfg.Provider.defaultSet && cfg.Models.Main != "" && cfg.Models.Main != cfg.Provider.Default {
		warns = append(warns, Warning{
			File: o.GlobalPath, Key: "models.main", Kind: WarnModelsMainOverridesDefault,
			Msg: fmt.Sprintf("[models].main = %q and [provider].default = %q name different endpoints; [models].main is used",
				cfg.Models.Main, cfg.Provider.Default),
		})
	}
	warns = append(warns, noteChatEndpointKeys(&cfg, o.GlobalPath)...)
	if o.HomeDir != "" {
		cfg.Session.StorageDir = ExpandHome(cfg.Session.StorageDir, o.HomeDir)
	}
	return cfg, warns, nil
}

// noteChatEndpointKeys returns one WarnEndpointKeyIgnored warning for each
// thinking or prompt_caching setting on an endpoint with api = "openai-chat".
// The chat adapter sends neither (it has no thinking level to request and no
// cache markers to place), so a value there changes nothing. "off", the empty
// string and prompt_caching = false are the no-op values and give no warning.
// The result is in endpoint-name order, thinking before prompt_caching. file is
// the path put in each warning's File; it may be empty.
func noteChatEndpointKeys(cfg *Config, file string) []Warning {
	var warns []Warning
	for _, name := range slices.Sorted(maps.Keys(cfg.Provider.Endpoints)) {
		ep := cfg.Provider.Endpoints[name]
		if ep.APIName() != provider.APIOpenAIChat {
			continue
		}
		if t := strings.ToLower(ep.Thinking); t != "" && t != "off" {
			warns = append(warns, Warning{
				File: file, Key: "provider." + name + ".thinking", Kind: WarnEndpointKeyIgnored,
				Msg: fmt.Sprintf("endpoint %q: thinking = %q has no effect for api = %q", name, ep.Thinking, ep.APIName()),
			})
		}
		if ep.PromptCaching {
			warns = append(warns, Warning{
				File: file, Key: "provider." + name + ".prompt_caching", Kind: WarnEndpointKeyIgnored,
				Msg: fmt.Sprintf("endpoint %q: prompt_caching = true has no effect for api = %q", name, ep.APIName()),
			})
		}
	}
	return warns
}

// mergeFile decodes one file over cfg.
//
// Decoding *into the already-populated struct* is what makes the merge
// per-key: BurntSushi/toml only assigns fields the file actually mentions, so
// a project file that sets one key leaves the global's other keys standing.
// Unmarshalling into a fresh struct and copying it over would blank them —
// the naive approach the instruction set warns about.
func mergeFile(cfg *Config, path string) ([]Warning, error) {
	// The path is supplied by the caller, which is the only component allowed
	// to read the environment (see Options). Nothing model- or
	// repository-controlled reaches here. gosec G304.
	data, err := os.ReadFile(path) // #nosec G304 -- caller-supplied config path
	if os.IsNotExist(err) {
		return nil, nil // a missing config file is not an error
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	// Decode to throwaway map to check secrets before decoding into cfg
	var md toml.MetaData
	var throwaway map[string]any
	md, err = toml.Decode(string(data), &throwaway)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	if err := checkSecrets(md, path); err != nil {
		return nil, err
	}

	// Now decode into cfg
	md, err = toml.Decode(string(data), cfg)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	var warns []Warning
	for _, key := range md.Undecoded() {
		// HookList.UnmarshalTOML checked every key of every hook, and an unknown one
		// is an error there. The decoder marks keys decoded only for [[hooks]] tables,
		// not for the inline form `hooks = [{...}]`, so skip both here.
		if k := key.String(); k == "hooks" || strings.HasPrefix(k, "hooks.") {
			continue
		}
		warns = append(warns, Warning{File: path, Key: key.String(), Kind: WarnUnknownKey})
	}

	// Range-check the tunable limits this file set; see limits.go.
	warns = append(warns, cfg.noteGlobalLimits(md, path)...)

	// Check the patch approval keys this file set; see patch.go.
	warns = append(warns, cfg.notePatchGlobal(md, path)...)

	// Record the [[hooks]] list the decode above validated; see hooks.go.
	cfg.noteGlobalHooks(path)

	// Warn if the [verify] test command was ignored; see VerifyCommand.
	warns = append(warns, noteGlobalVerify(md, path, throwaway)...)

	// Keep only the allow entries policy.ParseAllow accepts; warn for the rest.
	var allowWarns []Warning
	cfg.Policy.Allow, allowWarns = checkAllow(cfg.Policy.Allow, path)
	warns = append(warns, allowWarns...)

	// Same for deny entries.
	var denyWarns []Warning
	cfg.Policy.Deny, denyWarns = checkDeny(cfg.Policy.Deny, path)
	warns = append(warns, denyWarns...)

	// Convert provider.unknown entries to warnings and clear the slice
	if cfg.Provider.unknown != nil {
		for _, key := range cfg.Provider.unknown {
			warns = append(warns, Warning{File: path, Key: key, Kind: WarnUnknownKey})
		}
		cfg.Provider.unknown = nil
	}

	return warns, nil
}

// Limits on the [verify] test command, checked by checkVerifyCommand.
const (
	// maxVerifyArgs is the most elements a test command may hold.
	maxVerifyArgs = 32
	// maxVerifyArgBytes is the most bytes one element may hold.
	maxVerifyArgBytes = 256
)

// VerifyConfig is the [verify] table. It is read from the global file only:
// mergeProjectFile does not handle it, so a project file's [verify] is dropped
// with a WarnProjectIgnored warning for the table and one for each key, and its
// value is never read (a repository is untrusted input and a test command is a
// command line).
type VerifyConfig struct {
	// TestCommand is verify.test_command: the argv Kirsch offers to the user
	// after patches were applied and no command has run (m8-d8). Empty means none
	// is configured. It is only text to show: Kirsch never runs it.
	//
	// The App reads it: it is copied into the nudge event and the nudge session
	// line, and the TUI shows it on a notice card (step 4d of m8-d8) and
	// `kirsch run` carries it in the nudge event.
	TestCommand VerifyCommand `toml:"test_command"`
}

// VerifyCommand is the test command as an argv list: nil or empty when none is
// configured, otherwise 1 to 32 non-empty strings of at most 256 bytes with no
// control, format or line-separator character. See checkVerifyCommand.
type VerifyCommand []string

// UnmarshalTOML decodes the value of verify.test_command. It is called by
// BurntSushi/toml. It never returns an error: a value that does not validate
// leaves the command empty and the problem is reported as a warning by
// noteGlobalVerify, so a bad value can never stop Kirsch from starting (a plain
// []string field would fail the whole load on a wrong type). Because the decoder
// marks the key decoded before it calls this, the key is not reported as unknown.
func (v *VerifyCommand) UnmarshalTOML(data any) error {
	argv, problem := checkVerifyCommand(data)
	if problem != "" {
		*v = nil
		return nil
	}
	*v = argv
	return nil
}

// checkVerifyCommand is the one rule for verify.test_command, used by the
// unmarshaler and by noteGlobalVerify so the value and the warning cannot
// disagree. data is the decoded TOML value. It returns the argv and an empty
// problem when the value is an array of 0 to 32 strings, each 1 to 256 bytes
// with no control, format or line-separator character (an empty array means
// none configured). Otherwise argv is nil and problem is a short fixed sentence
// that names the first fault by position and kind, never the value itself,
// because the text of a rejected value must not reach a warning. A position is
// counted from 1 ("element 2" is the second string), as a person counts.
func checkVerifyCommand(data any) (argv []string, problem string) {
	var list []any
	switch v := data.(type) {
	case []any:
		list = v
	case []string:
		for _, s := range v {
			list = append(list, s)
		}
	default:
		return nil, "verify.test_command must be a list of strings, such as [\"go\", \"test\", \"./...\"]"
	}
	if len(list) > maxVerifyArgs {
		return nil, fmt.Sprintf("verify.test_command holds %d elements; at most %d are allowed", len(list), maxVerifyArgs)
	}
	out := make([]string, 0, len(list))
	for i, e := range list {
		pos := i + 1 // positions in messages count from 1
		s, ok := e.(string)
		if !ok {
			return nil, fmt.Sprintf("verify.test_command element %d is not a string", pos)
		}
		if s == "" {
			return nil, fmt.Sprintf("verify.test_command element %d is empty", pos)
		}
		if len(s) > maxVerifyArgBytes {
			return nil, fmt.Sprintf("verify.test_command element %d is longer than %d bytes", pos, maxVerifyArgBytes)
		}
		for _, r := range s {
			// Control and format characters (escape sequences, bidi marks, newlines)
			// have no place in a command the card will display. U+2028 and U+2029
			// (categories Zl and Zp) are neither, but some renderers break the line at
			// them, so they go too.
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
				return nil, fmt.Sprintf("verify.test_command element %d holds a control, format or line-separator character", pos)
			}
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, ""
	}
	return out, ""
}

// noteGlobalVerify returns a WarnVerifyIgnored warning when the global file set
// verify.test_command to a value checkVerifyCommand refuses. throwaway is the
// file's generic decode that mergeFile already holds; the value is read from it
// and checked again so the warning comes from the same rule that emptied the
// command. It returns nil when the key is not set or is valid.
func noteGlobalVerify(md toml.MetaData, path string, throwaway map[string]any) []Warning {
	if !md.IsDefined("verify", "test_command") {
		return nil
	}
	table, ok := throwaway["verify"].(map[string]any)
	if !ok {
		return nil
	}
	if _, problem := checkVerifyCommand(table["test_command"]); problem != "" {
		return []Warning{{
			File: path, Key: "verify.test_command", Kind: WarnVerifyIgnored,
			Msg: problem + "; ignored, no test command is configured",
		}}
	}
	return nil
}

// ProjectIgnoredFolderLink is the Msg of a WarnProjectFileIgnored warning whose
// reason is that the folder holding the project config (.kirsch) is a symlink.
// Callers compare Msg with it to give the remedy for that reason, which differs
// from the other one: the folder link has to be replaced by a real folder.
const ProjectIgnoredFolderLink = "project config ignored: its folder is a symlink"

// ProjectIgnoredFileLink is the Msg of a WarnProjectFileIgnored warning whose
// reason is that the config file itself is a symlink or not a regular file.
const ProjectIgnoredFileLink = "project config ignored: it is a symlink or not a regular file"

// readProjectConfig reads the project config file at path. A project file is
// repository content, so a symlink must not carry it out of the workspace.
//
// data is nil with refused "" and a nil error when the file, or the folder that
// holds it, does not exist. refused is non-empty, and nothing is read, when the
// folder holding the file or the file itself is a symlink, or the file is not a
// regular file; refused is the reason, for a warning. Otherwise data holds the
// file's bytes, never nil (an empty file gives an empty non-nil slice), read
// from the file the check saw: it is opened and compared with os.SameFile, so a
// link swapped in between is refused rather than followed. A failure to read is
// an error naming the path. Only the folder and the file are checked, as the
// workspace root itself is the operator's choice.
func readProjectConfig(path string) (data []byte, refused string, err error) {
	dir, derr := os.Lstat(filepath.Dir(path))
	if derr != nil && !errors.Is(derr, os.ErrNotExist) {
		return nil, "", fmt.Errorf("read %s: %w", path, derr)
	}
	if derr == nil && dir.Mode()&os.ModeSymlink != 0 {
		return nil, ProjectIgnoredFolderLink, nil
	}
	lst, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	if !lst.Mode().IsRegular() {
		return nil, ProjectIgnoredFileLink, nil
	}
	// The path is supplied by the caller, which is the only component allowed
	// to read the environment (see Options). Nothing model- or
	// repository-controlled reaches here. gosec G304.
	f, err := os.Open(path) // #nosec G304 -- caller-supplied config path, checked regular above
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	if !st.Mode().IsRegular() || !os.SameFile(lst, st) {
		return nil, ProjectIgnoredFileLink, nil
	}
	data, err = io.ReadAll(f)
	if err != nil {
		return nil, "", fmt.Errorf("read %s: %w", path, err)
	}
	if data == nil {
		data = []byte{}
	}
	return data, "", nil
}

// mergeProjectFile decodes a project config file over cfg. It enforces an
// allowlist of keys; every other key is ignored with a warning.
//
// The keys it takes are [context].project_files and these [policy] keys:
//   - allow: parsed with policy.ParseAllow into cfg.Policy.ProjectAllow, never
//     into cfg.Policy.Allow, and cfg.ProjectConfigSHA256 is set from the file's
//     exact bytes (a value only tests read). Whether the entries apply is the
//     caller's trust decision, made from the manifest of every covered file,
//     whose config part is cfg.ProjectConfigData.
//   - deny: parsed with policy.ParseDeny and appended to cfg.Policy.Deny. It
//     applies without trust, because a deny rule can only tighten.
//   - require_approval_for_patches and require_approval_for_commands, only when
//     true. For patches, true is the level ask.
//   - patch_approval, patch_auto_paths, patch_ask_paths and patch_auto_max_lines:
//     checked and recorded, not applied; ResolveLimits applies them by direction
//     and trust (patch.go).
//   - allow_session_scoped_grants, only when false.
//
// A value of those three that would loosen the global policy gets a warning, as
// do the other [policy] keys (env_passthrough, default_command_timeout_seconds).
//
// [[hooks]] is validated whole by the rules of the global file and recorded in
// cfg.hooks, applied by nothing here: Config.ResolveHooks(true) applies it, and only
// the caller knows the trust state. A list that does not validate is ignored whole
// with a WarnHookIgnored warning and the load goes on (H1).
//
// The thirteen tunable limits a project file may set (every key of limitSpecs
// except ui.*) are range-checked and recorded in cfg.limits.project, not applied:
// whether one applies depends on its direction rule and on trust, which the
// caller decides afterwards (Config.ResolveLimits). The two ui.* keys are global
// only and take the generic ignore warning.
//
// The file is read by readProjectConfig: a file that is a symlink or not
// regular, or that sits in a symlinked folder, is ignored whole with one
// warning. An accepted file's bytes are kept in cfg.ProjectConfigData.
func mergeProjectFile(cfg *Config, path string) ([]Warning, error) {
	// The path is supplied by the caller, which is the only component allowed
	// to read the environment (see Options). Nothing model- or
	// repository-controlled reaches here. gosec G304.
	data, refused, err := readProjectConfig(path)
	if err != nil {
		return nil, err
	}
	if refused != "" {
		return []Warning{{File: path, Kind: WarnProjectFileIgnored, Msg: refused}}, nil
	}
	if data == nil {
		return nil, nil // a missing config file is not an error
	}

	// Decode to throwaway map first
	var md toml.MetaData
	var decoded map[string]any
	md, err = toml.Decode(string(data), &decoded)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	// Check secrets before proceeding
	if err := checkSecrets(md, path); err != nil {
		return nil, err
	}
	// The file is accepted: these are the bytes trust will cover.
	cfg.ProjectConfigData = data
	cfg.limits.projectPath = path

	var warns []Warning
	// Refusal warnings for policy.allow entries. They are appended after the
	// warnings are sorted and de-duplicated by key, because every one of them
	// shares the key policy.allow.
	var allowRefusals []Warning

	// Known top-level config sections
	knownSections := map[string]bool{
		"provider":   true,
		"models":     true,
		"policy":     true,
		"context":    true,
		"session":    true,
		"ui":         true,
		"telemetry":  true,
		"agent":      true,
		"compaction": true,
		"tools":      true,
		"hooks":      true, // handled as one unit below; an old [hooks] table is refused there
	}

	// Walk every leaf key of the project file. context.project_files is merged
	// here and the keys in projectPolicyKeys are handed to
	// mergeProjectPolicyKey, which merges the ones the doc comment above names
	// and warns about the rest. Every other key is warned about and ignored,
	// except Hash-type keys, which are table headers.
	hooksDone := false
	for _, keyPath := range md.Keys() {
		keyStr := keyPath.String()

		// hooks and every hooks.* key are one unit: the array is validated whole
		// and recorded, once, however many keys it has (hooks.go).
		if keyStr == "hooks" || strings.HasPrefix(keyStr, "hooks.") {
			if !hooksDone {
				hooksDone = true
				warns = append(warns, mergeProjectHooks(cfg, decoded["hooks"], path)...)
			}
			continue
		}

		// Skip if it's the allowed key
		if keyStr == "context.project_files" {
			// Check if it's valid (list of strings)
			contextVal, hasContext := decoded["context"]
			if hasContext {
				contextTable, ok := contextVal.(map[string]any)
				if ok {
					if projectFilesVal, hasProjectFiles := contextTable["project_files"]; hasProjectFiles {
						if projectFilesList, ok := projectFilesVal.([]any); ok {
							allStrings := true
							projectFiles := []string{}
							for _, v := range projectFilesList {
								if s, ok := v.(string); ok {
									projectFiles = append(projectFiles, s)
								} else {
									allStrings = false
									break
								}
							}
							if allStrings {
								cfg.Context.ProjectFiles = projectFiles
								continue // Don't warn about valid project_files
							}
						}
					}
				}
			}
			// If we get here, project_files is invalid or missing
			warns = append(warns, Warning{File: path, Key: keyStr, Kind: WarnProjectIgnored, Msg: "context.project_files must be a list of strings; ignored"})
			continue
		}

		if w, handled := mergeProjectPolicyKey(cfg, keyStr, decoded, path, data, &allowRefusals); handled {
			warns = append(warns, w...)
			continue
		}
		// The patch approval keys are recorded the same way (patch.go).
		if w, handled := mergeProjectPatchKey(cfg, keyStr, decoded, path); handled {
			warns = append(warns, w...)
			continue
		}
		// The tunable limits a project file may set are only recorded here;
		// ResolveLimits applies them once the trust state is known.
		if w, handled := mergeProjectLimitKey(cfg, keyStr, decoded, path); handled {
			warns = append(warns, w...)
			continue
		}

		// Skip Hash-type keys (table headers)
		if md.Type(keyPath...) == "Hash" {
			continue
		}

		// Warn about everything else
		warns = append(warns, Warning{File: path, Key: keyStr, Kind: WarnProjectIgnored})
	}

	// Also warn about top-level unknown tables (sections that aren't recognized)
	// Iterate in sorted order for determinism
	for _, k := range slices.Sorted(maps.Keys(decoded)) {
		if !knownSections[k] && md.Type(k) == "Hash" {
			warns = append(warns, Warning{File: path, Key: k, Kind: WarnProjectIgnored})
		}
	}

	// Sort warns by Key and drop exact duplicates for determinism
	slices.SortFunc(warns, func(a, b Warning) int {
		return strings.Compare(a.Key, b.Key)
	})
	// Deduplicate by Key
	seen := make(map[string]bool)
	var deduped []Warning
	for _, w := range warns {
		if !seen[w.Key] {
			deduped = append(deduped, w)
			seen[w.Key] = true
		}
	}

	return append(deduped, allowRefusals...), nil
}

// projectPolicyKeys are the [policy] keys mergeProjectFile handles in
// mergeProjectPolicyKey; every other key under [policy] takes the generic
// ignore warning.
var projectPolicyKeys = map[string]bool{
	"policy.allow":                           true,
	"policy.deny":                            true,
	"policy.require_approval_for_patches":    true,
	"policy.require_approval_for_commands":   true,
	"policy.allow_session_scoped_grants":     true,
	"policy.env_passthrough":                 true,
	"policy.default_command_timeout_seconds": true,
}

// mergeProjectPolicyKey applies one [policy] key of a project file to cfg, per
// the rules on mergeProjectFile. handled is false when keyStr is not one of
// projectPolicyKeys, and nothing was done. data is the file's bytes, hashed for
// cfg.ProjectConfigSHA256 when policy.allow yields an entry; refusals collects
// the warnings for refused entries.
func mergeProjectPolicyKey(cfg *Config, keyStr string, decoded map[string]any, path string, data []byte, refusals *[]Warning) (warns []Warning, handled bool) {
	if !projectPolicyKeys[keyStr] {
		return nil, false
	}
	leaf := strings.TrimPrefix(keyStr, "policy.")
	var val any
	if table, ok := decoded["policy"].(map[string]any); ok {
		val = table[leaf]
	}
	ignored := func(msg string) []Warning {
		return []Warning{{File: path, Key: keyStr, Kind: WarnProjectIgnored, Msg: msg}}
	}

	switch keyStr {
	case "policy.allow":
		list, ok := toStringList(val)
		if !ok {
			return ignored("policy.allow must be a list of strings; ignored"), true
		}
		accepted, refused := policy.ParseAllow(list)
		for _, e := range accepted {
			cfg.Policy.ProjectAllow = append(cfg.Policy.ProjectAllow, e.String())
		}
		for _, r := range refused {
			*refusals = append(*refusals, allowRefusedWarning(path, r))
		}
		if len(cfg.Policy.ProjectAllow) > 0 {
			sum := sha256.Sum256(data)
			cfg.ProjectConfigSHA256 = hex.EncodeToString(sum[:])
		}
		return nil, true

	case "policy.deny":
		// A deny rule can only tighten, so a project file's entries apply
		// without trust: they are appended to the global ones.
		list, ok := toStringList(val)
		if !ok {
			return ignored("policy.deny must be a list of strings; ignored"), true
		}
		accepted, refused := policy.ParseDeny(list)
		for _, e := range accepted {
			cfg.Policy.Deny = append(cfg.Policy.Deny, e.String())
		}
		for _, r := range refused {
			*refusals = append(*refusals, denyRefusedWarning(path, r))
		}
		return nil, true

	case "policy.require_approval_for_patches", "policy.require_approval_for_commands":
		b, ok := val.(bool)
		if !ok {
			return ignored(fmt.Sprintf("key %q must be a boolean; ignored", keyStr)), true
		}
		if !b {
			return ignored(fmt.Sprintf("key %q = false would loosen the global policy; ignored", keyStr)), true
		}
		if keyStr == "policy.require_approval_for_patches" {
			cfg.Policy.RequireApprovalForPatches = true
			cfg.noteProjectPatchAlias() // true is the level ask, a tightening
		} else {
			cfg.Policy.RequireApprovalForCommands = true
		}
		return nil, true

	case "policy.allow_session_scoped_grants":
		b, ok := val.(bool)
		if !ok {
			return ignored(fmt.Sprintf("key %q must be a boolean; ignored", keyStr)), true
		}
		if b {
			return ignored(fmt.Sprintf("key %q = true would loosen the global policy; ignored", keyStr)), true
		}
		cfg.Policy.AllowSessionScopedGrants = false
		return nil, true
	}

	// env_passthrough and default_command_timeout_seconds: a project may not set
	// either, whatever the value.
	return ignored(fmt.Sprintf("key %q would loosen the global policy and a project config may not set it; ignored", keyStr)), true
}

// toStringList reads a decoded TOML array of strings. ok is false when v is not
// an array or any element is not a string.
func toStringList(v any) (list []string, ok bool) {
	items, isList := v.([]any)
	if !isList {
		return nil, false
	}
	for _, item := range items {
		s, isString := item.(string)
		if !isString {
			return nil, false
		}
		list = append(list, s)
	}
	return list, true
}

// allowRefusedWarning words the warning for one policy.allow entry that
// policy.ParseAllow refused.
func allowRefusedWarning(path string, r policy.AllowRefusal) Warning {
	return Warning{
		File: path, Key: "policy.allow", Kind: WarnAllowRefused,
		Msg: fmt.Sprintf("policy.allow entry %q refused: %s", r.Entry, r.Reason),
	}
}

// denyRefusedWarning words the warning for one policy.deny entry that
// policy.ParseDeny refused. It has the same kind as an allow refusal.
func denyRefusedWarning(path string, r policy.AllowRefusal) Warning {
	return Warning{
		File: path, Key: "policy.deny", Kind: WarnAllowRefused,
		Msg: fmt.Sprintf("policy.deny entry %q refused: %s", r.Entry, r.Reason),
	}
}

// checkDeny keeps the entries policy.ParseDeny accepts, in canonical form, and
// returns a warning for each one it refuses. It returns nil for nil or empty
// input.
func checkDeny(entries []string, path string) (kept []string, warns []Warning) {
	accepted, refused := policy.ParseDeny(entries)
	for _, e := range accepted {
		kept = append(kept, e.String())
	}
	for _, r := range refused {
		warns = append(warns, denyRefusedWarning(path, r))
	}
	return kept, warns
}

// checkAllow keeps the entries policy.ParseAllow accepts, in canonical form, and
// returns a warning for each one it refuses. It returns nil for nil or empty
// input, so an unset key leaves the config as Defaults built it.
func checkAllow(entries []string, path string) (kept []string, warns []Warning) {
	accepted, refused := policy.ParseAllow(entries)
	for _, e := range accepted {
		kept = append(kept, e.String())
	}
	for _, r := range refused {
		warns = append(warns, allowRefusedWarning(path, r))
	}
	return kept, warns
}

// checkSecrets refuses a config file that carries a credential.
//
// Checked against every key the file defines, decoded or not, so an unknown
// key named `api_key` is refused rather than merely warned about — being
// unrecognised is not a reason to tolerate a secret sitting in a file that
// people commit.
func checkSecrets(md toml.MetaData, path string) error {
	for _, key := range append(md.Keys(), md.Undecoded()...) {
		parts := key
		leaf := parts[len(parts)-1]
		if exemptKeys[strings.ToLower(leaf)] {
			continue
		}
		if !secretKeyRe.MatchString(leaf) {
			continue
		}
		if md.Type(key...) == "Hash" {
			continue // a table named e.g. [secrets] carries no value itself
		}
		// Multi-line and punctuated on purpose: printed to the user as
		// onboarding text rather than wrapped into another error.
		//nolint:staticcheck // ST1005: user-facing message, not an error fragment
		return fmt.Errorf(
			"%s: key %q looks like a credential\n\n"+
				"Kirsch never reads secrets from config files, because config files get "+
				"committed and shared. Set the value in an environment variable and name "+
				"that variable with `api_key_env` instead.",
			path, key.String())
	}
	return nil
}

// ApplyFlags overlays command-line values. Only non-zero fields override, so
// an unset flag leaves the file-derived value alone.
//
// A flag-supplied Provider.Default does not change the main endpoint when the
// global file sets [models].main, because MainEndpoint prefers Models.Main.
// When the two differ, Load emits WarnModelsMainOverridesDefault, and that
// warning names the global file and [provider].default although the value came
// from a flag.
func ApplyFlags(cfg *Config, f *Config) {
	if f.Provider.Default != "" {
		cfg.Provider.Default = f.Provider.Default
		cfg.Provider.defaultSet = true
	}
	// A flag can only turn offline on: --offline=false does not undo a config
	// value of true (m7-d6, assumption (a)).
	if f.Provider.Offline {
		cfg.Provider.Offline = true
	}
	if f.Session.StorageDir != "" {
		cfg.Session.StorageDir = f.Session.StorageDir
	}
	if f.Telemetry.DebugLog {
		cfg.Telemetry.DebugLog = true
	}
}

// ValidateCostCap reports whether v can be a session cost cap: zero (no cap) or
// a positive finite number of dollars. A negative, NaN or infinite value is an
// error. The caller names the source (the config key or the flag) around it.
func ValidateCostCap(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("must be a finite number, got %v", v)
	}
	if v < 0 {
		return fmt.Errorf("must not be negative, got %v", v)
	}
	return nil
}

// ApplyBudgetFlag sets cfg.Session.MaxCostUSD from the text of --budget-usd,
// replacing whatever the config files gave, including a cap of zero. Text that
// does not parse as a number, or that ValidateCostCap refuses, is an error that
// names --budget-usd. Call it after cfg.Validate, so that a bad config value is
// reported as one rather than being overridden unseen.
func ApplyBudgetFlag(cfg *Config, raw string) error {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return fmt.Errorf("--budget-usd: %q is not a number", raw)
	}
	if err := ValidateCostCap(v); err != nil {
		return fmt.Errorf("--budget-usd: %w", err)
	}
	cfg.Session.MaxCostUSD = v
	return nil
}

// ResolveModelFlag returns the endpoint name that the text of --model selects.
// The text is an endpoint name, or "endpoint/model" where model is exactly the
// model that endpoint is configured with. An exact endpoint name is tried
// first. Otherwise each endpoint name is tried in sorted order as a prefix of
// the text followed by "/", and the rest must equal that endpoint's model; the
// rest is everything after the prefix, so a model id that itself holds a "/"
// resolves. A prefix whose model does not match is skipped and the next
// endpoint is tried. If none matches, the error is the model mismatch for the
// first endpoint whose name was a prefix, or the unknown-endpoint error when no
// endpoint name was. Text that is empty or only whitespace is an error too.
// Every error names --model. It reads cfg and changes nothing; call it after
// cfg.Validate.
func ResolveModelFlag(cfg Config, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("--model: value is empty")
	}
	if _, ok := cfg.Provider.Endpoints[raw]; ok {
		return raw, nil
	}
	names := make([]string, 0, len(cfg.Provider.Endpoints))
	for name := range cfg.Provider.Endpoints {
		names = append(names, name)
	}
	sort.Strings(names)
	var mismatch error
	for _, name := range names {
		rest, ok := strings.CutPrefix(raw, name+"/")
		if !ok {
			continue
		}
		want := cfg.Provider.Endpoints[name].Model
		if rest == want {
			return name, nil
		}
		if mismatch == nil {
			mismatch = fmt.Errorf("--model: %q is not the model of endpoint %q (%s)", rest, name, want)
		}
	}
	if mismatch != nil {
		return "", mismatch
	}
	return "", fmt.Errorf("--model: unknown endpoint %q", raw)
}

// ExpandHome replaces a leading ~ with home. Path-valued keys only.
func ExpandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

// ResolveKey returns the endpoint's API key and the name of the variable that
// supplied it: KIRSCH_ + APIKeyEnv first, then APIKeyEnv. Both empty: "", "".
// An endpoint that does not need a key (NeedsKey) always gets "", "" and no
// variable is read.
func (e EndpointConfig) ResolveKey(getenv func(string) string) (key, source string) {
	if !e.NeedsKey() {
		return "", ""
	}
	// Try KIRSCH_ prefix first
	prefixedKey := "KIRSCH_" + e.APIKeyEnv
	if val := getenv(prefixedKey); val != "" {
		return val, prefixedKey
	}
	// Fall back to unprefixed
	if val := getenv(e.APIKeyEnv); val != "" {
		return val, e.APIKeyEnv
	}
	return "", ""
}

// IsOpenCodeHost reports whether baseURL points at OpenCode's gateway: its
// hostname, lower-cased and without the port, is opencode.ai or a subdomain of
// it. The gateway needs the x-opencode-session header and the ADR 0008
// data-flow notice applies, whatever the endpoint is named. A URL that does not
// parse, or has no host, is false. The match is on whole DNS labels, so
// evilopencode.ai and opencode.ai.evil.com are false, and userinfo cannot
// change the hostname url.Hostname returns.
func IsOpenCodeHost(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "opencode.ai" || strings.HasSuffix(host, ".opencode.ai")
}

// ValidateBaseURL checks an endpoint base_url. ADR 0008.
//
// The URL must parse and carry no userinfo. The scheme must be https or
// http (net/url lower-cases it, so HTTP:// is accepted). https accepts any
// non-empty host. http is accepted only on loopback: the name localhost
// (any case, no trailing dot), an IPv4 address in 127.0.0.0/8 written as a
// full dotted quad, or [::1]. Everything else over http is refused,
// including 0.0.0.0, [::], short or zero-padded IPv4 forms (127.1,
// 127.00.0.1), IPv4-mapped IPv6 and zoned addresses. The port is not
// checked.
func ValidateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("base_url parse error: %w", err)
	}

	// Reject userinfo
	if u.User != nil {
		return fmt.Errorf("base_url must not include userinfo")
	}

	// Scheme must be https or http
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("base_url scheme must be https or http, got %q", u.Scheme)
	}

	// Host must be non-empty
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("base_url must have a host")
	}

	// https requires just a non-empty host (already checked)
	if u.Scheme == "https" {
		return nil
	}

	// http is allowed only on loopback
	if isLoopbackHost(host) {
		return nil
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return fmt.Errorf("http is allowed only on loopback addresses")
	}

	// Not a valid address and not localhost
	return fmt.Errorf("http is allowed only on localhost or loopback addresses")
}

// isLoopbackHost reports whether host, as url.Hostname returns it, is loopback
// by the rule ValidateBaseURL applies to http: the name localhost (any case, no
// trailing dot), an IPv4 address in 127.0.0.0/8 written as a full dotted quad,
// or ::1. IPv4-mapped (::ffff:127.0.0.1) and zoned (::1%eth0) forms are not
// loopback: a mapped address is not Is4, and neither equals IPv6Loopback.
// TestValidateBaseURL and TestValidateBaseURLEdgeCases pin this.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if addr.Is4() {
		return addr.AsSlice()[0] == 127
	}
	return addr.Is6() && addr == netip.IPv6Loopback()
}

// IsLoopbackBaseURL reports whether raw is a URL whose host is loopback under
// exactly the rule ValidateBaseURL applies to http (see isLoopbackHost), whatever
// the scheme. A URL that does not parse, carries userinfo or has no host is
// false. It is the loopback fact model discovery uses for O34 pricing.
func IsLoopbackBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

// Validate reports configuration that parses but cannot be honoured.
func (c Config) Validate() error {
	// Validate [session].max_cost_usd: zero or a positive finite number.
	if err := ValidateCostCap(c.Session.MaxCostUSD); err != nil {
		return fmt.Errorf("[session] max_cost_usd: %w", err)
	}

	// Validate provider.default
	if _, ok := c.Provider.Endpoints[c.Provider.Default]; !ok {
		return fmt.Errorf("provider.default = %q; endpoint does not exist", c.Provider.Default)
	}

	// Validate [models].main, compact and quick: a named endpoint must exist.
	for _, r := range []struct{ key, val string }{
		{"models.main", c.Models.Main},
		{"models.compact", c.Models.Compact},
		{"models.quick", c.Models.Quick},
	} {
		if r.val == "" {
			continue
		}
		if _, ok := c.Provider.Endpoints[r.val]; !ok {
			return fmt.Errorf("%s = %q; endpoint does not exist", r.key, r.val)
		}
	}
	// Validate [models].fallback: an entry must exist, must not repeat an
	// earlier entry, and must not be the main endpoint.
	seenFallback := make(map[string]bool, len(c.Models.Fallback))
	for _, name := range c.Models.Fallback {
		if _, ok := c.Provider.Endpoints[name]; !ok {
			return fmt.Errorf("models.fallback entry %q; endpoint does not exist", name)
		}
		if seenFallback[name] {
			return fmt.Errorf("models.fallback entry %q; repeated", name)
		}
		seenFallback[name] = true
		if name == c.MainEndpoint() {
			return fmt.Errorf("models.fallback entry %q; is the main endpoint", name)
		}
	}

	// Validate each endpoint in sorted order
	endpoints := make([]string, 0, len(c.Provider.Endpoints))
	for name := range c.Provider.Endpoints {
		endpoints = append(endpoints, name)
	}
	sort.Strings(endpoints)

	for _, name := range endpoints {
		e := c.Provider.Endpoints[name]

		// Check required fields
		if e.BaseURL == "" {
			return fmt.Errorf("provider.%s.base_url is required", name)
		}
		if e.Auth == "" {
			return fmt.Errorf("provider.%s.auth is required", name)
		}
		// api_key_env names the key's variable; auth = "none" has no key, so it
		// is optional there and ignored if set.
		if e.NeedsKey() && e.APIKeyEnv == "" {
			return fmt.Errorf("provider.%s.api_key_env is required unless auth = %q", name, AuthNone)
		}
		if e.Model == "" {
			return fmt.Errorf("provider.%s.model is required", name)
		}

		// Check Auth is valid
		if e.Auth != "x-api-key" && e.Auth != "bearer" && e.Auth != AuthNone {
			return fmt.Errorf("provider.%s.auth = %q; want x-api-key, bearer or none", name, e.Auth)
		}

		// Check api names an adapter. The names come from the provider package,
		// the one list the adapter registry also uses (ADR 0011).
		api := e.APIName()
		if !provider.ValidAPI(api) {
			return fmt.Errorf("provider.%s.api = %q; want one of %s",
				name, e.API, strings.Join(provider.APINames(), ", "))
		}
		// The Chat Completions adapter sends the key only as "Authorization:
		// Bearer" (or sends no header when there is no key), so it accepts auth
		// = "bearer" or "none" and cannot honour "x-api-key". Failing at load
		// beats sending the key in a header the server ignores.
		if api == provider.APIOpenAIChat && e.Auth == "x-api-key" {
			return fmt.Errorf("provider.%s.auth = %q; api %q sends the key as a bearer token, so auth must be \"bearer\" or \"none\"",
				name, e.Auth, api)
		}
		// Discovery (GET /v1/models) is implemented for the Chat Completions
		// wire format only.
		if e.Discover && api != provider.APIOpenAIChat {
			return fmt.Errorf("provider.%s.discover = true; api %q does not support discovery, only %q does",
				name, api, provider.APIOpenAIChat)
		}

		// Check Thinking is valid
		switch e.Thinking {
		case "off", "low", "medium", "high":
		default:
			return fmt.Errorf("provider.%s.thinking = %q; want one of off, low, medium, high", name, e.Thinking)
		}

		// Validate BaseURL
		if err := ValidateBaseURL(e.BaseURL); err != nil {
			return fmt.Errorf("provider.%s.base_url: %w", name, err)
		}

		if err := validateQuotas(name, c.Provider.Quotas[name]); err != nil {
			return err
		}
	}

	if c.Policy.DefaultCommandTimeoutSeconds <= 0 {
		return fmt.Errorf("policy.default_command_timeout_seconds = %d; want a positive number",
			c.Policy.DefaultCommandTimeoutSeconds)
	}
	if c.Context.MaxProjectContextBytes < 0 {
		return fmt.Errorf("context.max_project_context_bytes = %d; want zero or more",
			c.Context.MaxProjectContextBytes)
	}
	return nil
}

// GlobalPath returns the global config location for the given environment.
// Resolved by the caller, never inside Load.
func GlobalPath(xdgConfigHome, home string) string {
	if xdgConfigHome != "" {
		return filepath.Join(xdgConfigHome, "kirsch", "config.toml")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "kirsch", "config.toml")
}

// ModelsPath returns the user's model catalog location for the given
// environment: models.toml in the same directory as GlobalPath. Resolved by the
// caller; an empty result means there is no home to look in.
func ModelsPath(xdgConfigHome, home string) string {
	global := GlobalPath(xdgConfigHome, home)
	if global == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(global), "models.toml")
}

// ProjectPath returns the per-workspace config location.
func ProjectPath(workspaceRoot string) string {
	if workspaceRoot == "" {
		return ""
	}
	return filepath.Join(workspaceRoot, ".kirsch", "config.toml")
}

// MainEndpoint returns the endpoint that plays the main role: [models].main
// when set, otherwise [provider].default (plan amendment 104, D7).
func (c Config) MainEndpoint() string {
	if c.Models.Main != "" {
		return c.Models.Main
	}
	return c.Provider.Default
}

// Roles returns the endpoints assigned to roles, in the form model.Resolve
// takes. Main is MainEndpoint: [models].main, or [provider].default when that
// is empty. It does not include the App's session override of the main endpoint,
// so the App does not use Roles to place a role (see App.compactEndpoint).
// Fallback is a copy, so changing it leaves c untouched.
func (c Config) Roles() model.Roles {
	return model.Roles{
		Main:     c.MainEndpoint(),
		Compact:  c.Models.Compact,
		Quick:    c.Models.Quick,
		Fallback: slices.Clone(c.Models.Fallback),
	}
}

// EndpointModels returns each endpoint's model id, keyed by endpoint name, in
// the form model.Resolve takes.
func (c Config) EndpointModels() map[string]string {
	m := make(map[string]string, len(c.Provider.Endpoints))
	for name, e := range c.Provider.Endpoints {
		m[name] = e.Model
	}
	return m
}
