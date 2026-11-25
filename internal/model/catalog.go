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
	// Compat holds per-model wire-compatibility flags. The catalog parses and
	// carries them; no flag is defined or read in Milestone 6.
	Compat map[string]bool
}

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

// clone returns a copy of m that shares no mutable state with it: the Compat
// map is copied, and a nil map stays nil. Every path that hands a row out of a
// Catalog, or copies one between catalogs, goes through it.
func (m ModelInfo) clone() ModelInfo {
	if m.Compat != nil {
		c := make(map[string]bool, len(m.Compat))
		for k, v := range m.Compat {
			c[k] = v
		}
		m.Compat = c
	}
	return m
}

// Catalog is a set of model rows keyed by id. It is immutable after
// construction, so it is safe for concurrent use: Lookup and Rows return rows
// whose Compat map is a copy, so a caller's writes cannot reach the catalog.
type Catalog struct {
	rows map[string]ModelInfo
}

// rawRow is one [[model]] table as decoded. The rates are pointers so that a
// missing key can be told from an explicit zero.
type rawRow struct {
	ID                string          `toml:"id"`
	ContextWindow     int             `toml:"context_window"`
	MaxOutput         int             `toml:"max_output"`
	Pricing           string          `toml:"pricing"`
	InputPerMTok      *float64        `toml:"input_per_mtok"`
	OutputPerMTok     *float64        `toml:"output_per_mtok"`
	CacheReadPerMTok  *float64        `toml:"cache_read_per_mtok"`
	CacheWritePerMTok *float64        `toml:"cache_write_per_mtok"`
	Unverified        bool            `toml:"unverified"`
	Source            string          `toml:"source"`
	Compat            map[string]bool `toml:"compat"`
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
	merged := make(map[string]ModelInfo, len(Embedded().rows)+len(userRows))
	for id, m := range Embedded().rows {
		merged[id] = m.clone()
	}
	for id, m := range userRows {
		merged[id] = m
	}
	return &Catalog{rows: merged}, nil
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

// validate checks one decoded row and converts it to a ModelInfo. Every
// required or enumerated field is guarded explicitly.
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
	info := ModelInfo{
		ID:            r.ID,
		Known:         true,
		ContextWindow: r.ContextWindow,
		MaxOutput:     r.MaxOutput,
		Unverified:    r.Unverified,
		Compat:        r.Compat,
	}
	// Every rate must be a finite number whatever the pricing kind: NaN and
	// +-Inf pass the sign checks below and would make Cost return NaN or Inf.
	for _, rt := range []struct {
		key string
		v   *float64
	}{
		{"input_per_mtok", r.InputPerMTok},
		{"output_per_mtok", r.OutputPerMTok},
		{"cache_read_per_mtok", r.CacheReadPerMTok},
		{"cache_write_per_mtok", r.CacheWritePerMTok},
	} {
		if rt.v != nil && (math.IsNaN(*rt.v) || math.IsInf(*rt.v, 0)) {
			return ModelInfo{}, fmt.Errorf("%s must be a finite number, got %v", rt.key, *rt.v)
		}
	}
	switch r.Pricing {
	case "per_token":
		info.Pricing = PricingPerToken
		rates := []struct {
			key string
			in  *float64
			out *float64
			pos bool // must be > 0, not just >= 0
		}{
			{"input_per_mtok", r.InputPerMTok, &info.InputPerMTok, true},
			{"output_per_mtok", r.OutputPerMTok, &info.OutputPerMTok, true},
			{"cache_read_per_mtok", r.CacheReadPerMTok, &info.CacheReadPerMTok, false},
			{"cache_write_per_mtok", r.CacheWritePerMTok, &info.CacheWritePerMTok, false},
		}
		for _, rt := range rates {
			if rt.in == nil {
				return ModelInfo{}, fmt.Errorf("%s is required when pricing is %q", rt.key, r.Pricing)
			}
			if *rt.in < 0 || (rt.pos && *rt.in == 0) {
				bound := ">= 0"
				if rt.pos {
					bound = "> 0"
				}
				return ModelInfo{}, fmt.Errorf("%s must be %s, got %v", rt.key, bound, *rt.in)
			}
			*rt.out = *rt.in
		}
	case "flat", "unknown":
		if r.Pricing == "flat" {
			info.Pricing = PricingFlat
		}
		for _, rt := range []struct {
			key string
			v   *float64
		}{
			{"input_per_mtok", r.InputPerMTok},
			{"output_per_mtok", r.OutputPerMTok},
			{"cache_read_per_mtok", r.CacheReadPerMTok},
			{"cache_write_per_mtok", r.CacheWritePerMTok},
		} {
			if rt.v != nil && *rt.v != 0 {
				return ModelInfo{}, fmt.Errorf("%s must be absent or 0 when pricing is %q, got %v", rt.key, r.Pricing, *rt.v)
			}
		}
	default:
		return ModelInfo{}, fmt.Errorf("pricing must be \"per_token\", \"flat\" or \"unknown\", got %q", r.Pricing)
	}
	return info, nil
}

// Lookup returns the row for id. For an id the catalog does not hold it returns
// the fallback: Known false, the conservative budget as the window,
// UnknownModelMaxOutput as the output limit, and PricingUnknown.
func (c *Catalog) Lookup(id string) ModelInfo {
	if m, ok := c.rows[id]; ok {
		return m.clone()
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

// ConservativeBudget returns the smallest context window among all rows. Lookup
// uses it for a model the catalog does not know.
func (c *Catalog) ConservativeBudget() int {
	w, _ := c.conservativeLimits()
	return w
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
		out = append(out, m.clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
