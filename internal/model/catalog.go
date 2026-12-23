// Package model holds the model catalog: the table of known models, their
// limits and their prices, kept in data rather than in Go.
//
// The catalog is an embedded snapshot (models.toml) plus an optional user file
// whose rows override the snapshot by id. The package is a leaf: it imports no
// other internal package, and callers pass the user-file path in.
package model

import (
	"bytes"
	_ "embed" // for the models.toml snapshot
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

// embeddedTOML is the snapshot compiled into the binary.
//
//go:embed models.toml
var embeddedTOML []byte

// Pricing identifies the pricing model for a model.
type Pricing int

const (
	// PricingUnknown: no figures, so cost displays as ?.
	PricingUnknown Pricing = iota
	// PricingPerToken: USD per million tokens, from the catalog row.
	PricingPerToken
	// PricingFlat: a subscription, so the UI shows usage, not money.
	PricingFlat
)

// UnknownModelMaxOutput is the output limit for a model not in the catalog (plan amendment 100).
const UnknownModelMaxOutput = 16384

// UnknownModelMaxContextWindow is the most context window a model not in the
// catalog is given: 128,000 tokens. The fallback is the smallest window in the
// table, but never above this figure, so adding or removing a row (the smallest
// row was 128,000 until the table was updated on 2026-12-15, then 200,000)
// cannot raise the window assumed for a model Kirsch knows nothing about. A row
// with a smaller window still lowers it.
const UnknownModelMaxContextWindow = 128000

// ModelInfo holds information about one model.
type ModelInfo struct {
	// ID is the model identifier.
	ID string
	// Known is true if this model has a catalog row; false for the fallback.
	Known bool
	// ContextWindow is the maximum context window size.
	ContextWindow int
	// MaxOutput is the maximum output tokens.
	MaxOutput int
	// Pricing is the pricing model for this model.
	Pricing Pricing
	// InputPerMTok is the input cost in USD per million tokens (PricingPerToken only).
	InputPerMTok float64
	// OutputPerMTok is the output cost in USD per million tokens (PricingPerToken only).
	OutputPerMTok float64
	// CacheReadPerMTok is the cache read cost in USD per million tokens (PricingPerToken only).
	CacheReadPerMTok float64
	// CacheWritePerMTok is the cache write cost in USD per million tokens (PricingPerToken only).
	CacheWritePerMTok float64
	// Unverified is true when the row's figures are not yet confirmed against a published source.
	Unverified bool
	// Compat holds the model's wire-compatibility flags, from the row's
	// [model.compat] table. The zero value (no table) means no flag is set and
	// the request is built as for any model without a catalog entry.
	Compat Compat
}

// Compat holds per-model wire-compatibility flags: places where a model, or the
// endpoint serving it, departs from the wire format its api names. It is a
// value type with no reference fields, so a ModelInfo copy shares nothing with
// the catalog row. The zero value means "behave as for an unknown model".
//
// Each flag is parsed, validated, and carried onto the request, where the
// encoder of the model's wire format reads it:
//   - BetweenTools: anthropic-messages only.
//   - NoParallelTools, with tools: openai-chat sends parallel_tool_calls false;
//     anthropic-messages sends tool_choice auto with disable_parallel_tool_use.
//   - StrictTools, with tools: openai-chat sets function.strict on each tool;
//     anthropic-messages does not send it (unverified there).
//   - MaxTokensField: openai-chat only; anthropic-messages needs max_tokens.
type Compat struct {
	// BetweenTools opts the model in to interleaved thinking between tool calls
	// when thinking is off: the anthropic-messages encoder then sends
	// between_tools with effort high. Absent or false sends neither field.
	BetweenTools bool `toml:"between_tools"`
	// NoParallelTools asks the encoder to stop the model calling several tools
	// in one turn. It has an effect only when the request has tools.
	NoParallelTools bool `toml:"no_parallel_tools"`
	// StrictTools asks the encoder to mark tool definitions as strict (openai-chat
	// only; it has an effect only when the request has tools).
	StrictTools bool `toml:"strict_tools"`
	// MaxTokensField names the request field that carries the output limit:
	// "max_tokens" (also the meaning when empty or absent) or
	// "max_completion_tokens". Any other value is a load error.
	MaxTokensField string `toml:"max_tokens_field"`
}

// Values MaxTokensField may take, besides the empty string.
const (
	// MaxTokensFieldMaxTokens is the default output-limit field.
	MaxTokensFieldMaxTokens = "max_tokens"
	// MaxTokensFieldMaxCompletionTokens is the field some chat endpoints use instead.
	MaxTokensFieldMaxCompletionTokens = "max_completion_tokens"
)

// Cost computes the USD cost for the given token counts.
// For PricingPerToken models, it returns the sum of each token count divided by 1e6
// and multiplied by the respective price. For PricingFlat and PricingUnknown models,
// it returns 0 and false.
func (m ModelInfo) Cost(in, out, cacheRead, cacheWrite int64) (usd float64, ok bool) {
	if m.Pricing != PricingPerToken {
		return 0, false
	}
	return (float64(in)*m.InputPerMTok + float64(out)*m.OutputPerMTok +
		float64(cacheRead)*m.CacheReadPerMTok + float64(cacheWrite)*m.CacheWritePerMTok) / 1e6, true
}

// CostState returns the string form of a Pricing value that the TUI receives in
// SessionUsageMsg.CostState: "per_token", "flat", or "unknown" for any other value.
func CostState(p Pricing) string {
	switch p {
	case PricingPerToken:
		return "per_token"
	case PricingFlat:
		return "flat"
	default:
		return "unknown"
	}
}

// Catalog is a set of model rows keyed by id. It is immutable after
// construction, so it is safe for concurrent use: ModelInfo holds no map, slice
// or pointer, so Lookup and Rows return copies and a caller's writes cannot
// reach the catalog. A field of reference type added to ModelInfo or Compat
// would break that, and TestRowsAndLookupDoNotShareCompat is there to catch it.
type Catalog struct {
	rows map[string]ModelInfo
}

// rawRow is one [[model]] table as decoded. The rates are pointers so that a
// missing key can be told from an explicit zero.
type rawRow struct {
	ID                string   `toml:"id"`
	ContextWindow     int      `toml:"context_window"`
	MaxOutput         int      `toml:"max_output"`
	Pricing           string   `toml:"pricing"`
	InputPerMTok      *float64 `toml:"input_per_mtok"`
	OutputPerMTok     *float64 `toml:"output_per_mtok"`
	CacheReadPerMTok  *float64 `toml:"cache_read_per_mtok"`
	CacheWritePerMTok *float64 `toml:"cache_write_per_mtok"`
	Unverified        bool     `toml:"unverified"`
	Source            string   `toml:"source"`
	Compat            Compat   `toml:"compat"`
}

// MaxRatePerMTok is the ceiling on any rate in a catalog row, in USD per
// million tokens. A rate above it is a validation error: it is far past any
// real price, and it keeps rates well clear of the float64 range where Cost
// would overflow to +Inf.
const MaxRatePerMTok = 1e6

// rateField describes one rate column: its TOML key, how to read it from a
// decoded row, where it lands in a ModelInfo, and whether per-token pricing
// requires it to be > 0 rather than >= 0. The loops in validate walk rateFields,
// so a rate listed there is checked by those loops.
type rateField struct {
	key string
	raw func(*rawRow) *float64
	out func(*ModelInfo) *float64
	pos bool
}

// rateFields lists the rate columns of rawRow. TestRateFieldsCoverEveryRawRate
// fails when a *float64 field of rawRow is missing from it.
var rateFields = []rateField{
	{"input_per_mtok", func(r *rawRow) *float64 { return r.InputPerMTok }, func(m *ModelInfo) *float64 { return &m.InputPerMTok }, true},
	{"output_per_mtok", func(r *rawRow) *float64 { return r.OutputPerMTok }, func(m *ModelInfo) *float64 { return &m.OutputPerMTok }, true},
	{"cache_read_per_mtok", func(r *rawRow) *float64 { return r.CacheReadPerMTok }, func(m *ModelInfo) *float64 { return &m.CacheReadPerMTok }, false},
	{"cache_write_per_mtok", func(r *rawRow) *float64 { return r.CacheWritePerMTok }, func(m *ModelInfo) *float64 { return &m.CacheWritePerMTok }, false},
}

// rawFile is the whole file as decoded.
type rawFile struct {
	Model []rawRow `toml:"model"`
}

var (
	embeddedOnce    sync.Once
	embeddedCatalog *Catalog
)

// Embedded returns the catalog parsed from the embedded snapshot. The snapshot
// is parsed once. A parse or validation failure panics: the file is compiled
// into the binary, so a bad one is a programmer error that a test catches.
func Embedded() *Catalog {
	embeddedOnce.Do(func() {
		rows, err := parseRows(embeddedTOML, "embedded models.toml")
		if err != nil {
			panic(err)
		}
		embeddedCatalog = &Catalog{rows: rows}
	})
	return embeddedCatalog
}

// Load returns the embedded catalog with the rows of the file at userPath laid
// over it. A user row replaces the whole embedded row with the same id; a row
// with a new id is added. An empty userPath, or a file that does not exist, means
// no user file and returns the embedded catalog. Any other read error, a TOML
// syntax error, an unknown key or a validation failure returns an error naming
// the file (and the line, where the decoder reports one).
func Load(userPath string) (*Catalog, error) {
	if userPath == "" {
		return Embedded(), nil
	}
	data, err := os.ReadFile(userPath) // #nosec G304 -- the caller names the user's own catalog file
	if errors.Is(err, fs.ErrNotExist) {
		return Embedded(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", userPath, err)
	}
	userRows, err := parseRows(data, userPath)
	if err != nil {
		return nil, err
	}
	return overlay(Embedded(), userRows), nil
}

// overlay returns a new catalog holding base's rows with user's laid over them:
// a user row replaces the base row with the same id, and a new id is added. It
// copies the rows, so neither base nor user is changed or shared with the
// result.
func overlay(base *Catalog, user map[string]ModelInfo) *Catalog {
	merged := make(map[string]ModelInfo, len(base.rows)+len(user))
	for id, m := range base.rows {
		merged[id] = m
	}
	for id, m := range user {
		merged[id] = m
	}
	return &Catalog{rows: merged}
}

// formatRate prints a rate as a plain decimal below 1e15, so the ceiling shows
// as 1000000 rather than 1e+06, and in exponent form from 1e15 up, so a huge
// value such as 1e308 stays short.
func formatRate(v float64) string {
	if v < 1e15 {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// parseRows decodes and validates one catalog file. name is the file path used
// in error messages. Unknown keys are an error, and so is any row that fails
// validate; ids must be unique within the file.
func parseRows(data []byte, name string) (map[string]ModelInfo, error) {
	var f rawFile
	md, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&f)
	if err != nil {
		var perr toml.ParseError
		if errors.As(err, &perr) {
			return nil, fmt.Errorf("%s: line %d: %s", name, perr.Position.Line, perr.Message)
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if un := md.Undecoded(); len(un) > 0 {
		keys := make([]string, len(un))
		for i, k := range un {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("%s: unknown key(s): %s", name, strings.Join(keys, ", "))
	}
	rows := make(map[string]ModelInfo, len(f.Model))
	for i, r := range f.Model {
		info, err := r.validate()
		if err != nil {
			return nil, fmt.Errorf("%s: model #%d (%q): %w", name, i+1, r.ID, err)
		}
		if _, dup := rows[info.ID]; dup {
			return nil, fmt.Errorf("%s: duplicate id %q", name, info.ID)
		}
		rows[info.ID] = info
	}
	return rows, nil
}

// validate checks one decoded row and converts it to a ModelInfo.
func (r rawRow) validate() (ModelInfo, error) {
	if r.ID == "" {
		return ModelInfo{}, errors.New("id is required and must not be empty")
	}
	if r.ContextWindow <= 0 {
		return ModelInfo{}, fmt.Errorf("context_window must be > 0, got %d", r.ContextWindow)
	}
	if r.MaxOutput <= 0 {
		return ModelInfo{}, fmt.Errorf("max_output must be > 0, got %d", r.MaxOutput)
	}
	if r.MaxOutput > r.ContextWindow {
		return ModelInfo{}, fmt.Errorf("max_output %d must not exceed context_window %d", r.MaxOutput, r.ContextWindow)
	}
	switch r.Compat.MaxTokensField {
	case "", MaxTokensFieldMaxTokens, MaxTokensFieldMaxCompletionTokens:
	default:
		return ModelInfo{}, fmt.Errorf("compat.max_tokens_field must be \"max_tokens\" or \"max_completion_tokens\", got %q", r.Compat.MaxTokensField)
	}
	info := ModelInfo{
		ID:            r.ID,
		Known:         true,
		ContextWindow: r.ContextWindow,
		MaxOutput:     r.MaxOutput,
		Unverified:    r.Unverified,
		Compat:        r.Compat,
	}
	// A rate that is present must be a finite number no larger than
	// MaxRatePerMTok, checked before the pricing-kind rules below. For a
	// per_token row this is what rejects NaN, which passes the sign checks and
	// would make Cost return NaN; +Inf is also above the ceiling, and -Inf gets
	// a clearer message here than from the sign check. For a flat or unknown row
	// the "absent or 0" rule rejects these values and any rate above the
	// ceiling as well, so there this check changes the message, not the outcome.
	for _, rf := range rateFields {
		v := rf.raw(&r)
		if v == nil {
			continue
		}
		if math.IsNaN(*v) || math.IsInf(*v, 0) {
			return ModelInfo{}, fmt.Errorf("%s must be a finite number, got %v", rf.key, *v)
		}
		if *v > MaxRatePerMTok {
			return ModelInfo{}, fmt.Errorf("%s must be <= %s, got %s", rf.key, formatRate(MaxRatePerMTok), formatRate(*v))
		}
	}
	switch r.Pricing {
	case "per_token":
		info.Pricing = PricingPerToken
		for _, rf := range rateFields {
			in := rf.raw(&r)
			if in == nil {
				return ModelInfo{}, fmt.Errorf("%s is required when pricing is %q", rf.key, r.Pricing)
			}
			if *in < 0 || (rf.pos && *in == 0) {
				bound := ">= 0"
				if rf.pos {
					bound = "> 0"
				}
				return ModelInfo{}, fmt.Errorf("%s must be %s, got %v", rf.key, bound, *in)
			}
			*rf.out(&info) = *in
		}
	case "flat", "unknown":
		if r.Pricing == "flat" {
			info.Pricing = PricingFlat
		}
		for _, rf := range rateFields {
			if v := rf.raw(&r); v != nil && *v != 0 {
				return ModelInfo{}, fmt.Errorf("%s must be absent or 0 when pricing is %q, got %v", rf.key, r.Pricing, *v)
			}
		}
	default:
		return ModelInfo{}, fmt.Errorf("pricing must be \"per_token\", \"flat\" or \"unknown\", got %q", r.Pricing)
	}
	return info, nil
}

// Lookup returns the row for id. For an id the catalog does not hold it returns
// the fallback: Known false, the conservative budget (at most
// UnknownModelMaxContextWindow) as the window,
// UnknownModelMaxOutput as the output limit, and PricingUnknown.
func (c *Catalog) Lookup(id string) ModelInfo {
	if m, ok := c.rows[id]; ok {
		return m
	}
	return ModelInfo{
		ID:            id,
		Known:         false,
		ContextWindow: c.ConservativeBudget(),
		MaxOutput:     UnknownModelMaxOutput,
		Pricing:       PricingUnknown,
	}
}

// conservativeLimits returns the context window and maximum output of the most
// constrained row, from one scan. The seed is the first row visited rather than
// a sentinel, so no row value can sit above it. Rows tie on the window by taking
// the smaller MaxOutput, which makes the result independent of map iteration
// order. An empty catalog returns 0, 0.
func (c *Catalog) conservativeLimits() (window, maxOut int) {
	first := true
	for _, m := range c.rows {
		switch {
		case first,
			m.ContextWindow < window,
			m.ContextWindow == window && m.MaxOutput < maxOut:
			window, maxOut = m.ContextWindow, m.MaxOutput
			first = false
		}
	}
	return window, maxOut
}

// ConservativeBudget returns the context window Lookup gives a model the catalog
// does not know: the smallest window among all rows, held to at most
// UnknownModelMaxContextWindow. An empty catalog returns 0.
func (c *Catalog) ConservativeBudget() int {
	w, _ := c.conservativeLimits()
	return min(w, UnknownModelMaxContextWindow)
}

// ConservativeMaxOutput returns the smallest MaxOutput among the rows that share
// the smallest context window. It is a figure from the rows and not the output
// limit for an unknown model: that is UnknownModelMaxOutput.
func (c *Catalog) ConservativeMaxOutput() int {
	_, o := c.conservativeLimits()
	return o
}

// Rows returns every row, sorted by ID.
func (c *Catalog) Rows() []ModelInfo {
	out := make([]ModelInfo, 0, len(c.rows))
	for _, m := range c.rows {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
