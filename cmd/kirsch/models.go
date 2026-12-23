package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
	"github.com/djm56/kirsch/internal/netguard"
)

// modelRow is one line of `kirsch models`: a configured endpoint, the catalog
// facts for its model, and the roles assigned to it. The JSON tags are the
// `--json` field names; TestModelsJSON checks the key set against a literal.
type modelRow struct {
	Endpoint      string   `json:"endpoint"`
	Model         string   `json:"model"`
	Known         bool     `json:"known"`
	ContextWindow int      `json:"context_window"`
	MaxOutput     int      `json:"max_output"`
	Pricing       string   `json:"pricing"`
	Unverified    bool     `json:"unverified"`
	Roles         []string `json:"roles"`
	// Discovered is true for a row that came from the endpoint's GET /v1/models
	// listing and not from config; such a row has no roles.
	Discovered bool `json:"discovered"`
}

// discoveredRolesText is the ROLES cell of a discovered row, which holds no role.
const discoveredRolesText = "(discovered)"

// modelRows returns one row per key of cfg.Provider.Endpoints, sorted by
// endpoint name. Window, output limit and pricing come from cat.Lookup, so a
// model the catalog lacks carries Lookup's fallback figures and Known false.
// Roles come from cfg.Roles(): main, compact and quick are placed through
// model.Roles.Endpoint, which sends an unset compact or quick to the main
// endpoint, and each Fallback entry is placed as "fallback <position>", counting
// from 1. An error from Endpoint is returned with no rows; that branch is
// defensive, because no role in the list passed to Endpoint lacks a case there
// today, and no test reaches it.
//
// found holds the ids discovered per endpoint name (nil when none). After an
// endpoint's configured row come one Discovered row per id other than the
// configured model, in the order given, with figures from cat.DiscoveredInfo
// (flat pricing on a loopback base_url, unknown elsewhere, O34) and no roles.
func modelRows(cfg config.Config, cat *model.Catalog, found map[string][]string) ([]modelRow, error) {
	roles := cfg.Roles()
	assigned := make(map[string][]string)
	for _, role := range []model.Role{model.RoleMain, model.RoleCompact, model.RoleQuick} {
		name, err := roles.Endpoint(role)
		if err != nil {
			return nil, err
		}
		assigned[name] = append(assigned[name], string(role))
	}
	for i, name := range roles.Fallback {
		assigned[name] = append(assigned[name], "fallback "+strconv.Itoa(i+1))
	}

	names := make([]string, 0, len(cfg.Provider.Endpoints))
	for name := range cfg.Provider.Endpoints {
		names = append(names, name)
	}
	sort.Strings(names)

	rows := make([]modelRow, 0, len(names))
	for _, name := range names {
		id := cfg.Provider.Endpoints[name].Model
		info := cat.Lookup(id)
		r := assigned[name]
		if r == nil {
			r = []string{}
		}
		rows = append(rows, modelRow{
			Endpoint:      name,
			Model:         id,
			Known:         info.Known,
			ContextWindow: info.ContextWindow,
			MaxOutput:     info.MaxOutput,
			Pricing:       model.CostState(info.Pricing),
			Unverified:    info.Unverified,
			Roles:         r,
		})
		if len(found[name]) == 0 {
			continue
		}
		loopback := config.IsLoopbackBaseURL(cfg.Provider.Endpoints[name].BaseURL)
		for _, did := range found[name] {
			if did == id {
				continue
			}
			info := cat.DiscoveredInfo(did, loopback)
			rows = append(rows, modelRow{
				Endpoint:      name,
				Model:         did,
				Known:         info.Known,
				ContextWindow: info.ContextWindow,
				MaxOutput:     info.MaxOutput,
				Pricing:       model.CostState(info.Pricing),
				Unverified:    info.Unverified,
				Roles:         []string{},
				Discovered:    true,
			})
		}
	}
	return rows, nil
}

// offlineFetch returns the discovery request discoverEndpoints uses in offline
// mode: model.Discover over the guarded transport (no proxy, and a refusal to
// connect to any address that is not loopback, which also covers a name that
// resolves elsewhere). It is the second line behind config.MayCallEndpoint, which
// discoverEndpoints applies to the base_url first. It is a variable so a test can
// see that offline mode asks for it and offline off does not.
var offlineFetch = func() model.DiscoveryFetch {
	return model.DiscoverVia(netguard.Transport())
}

// discoverEndpoints asks each endpoint with Discover set for its model ids and
// returns them by endpoint name. It never fails: an endpoint that needs a key
// and has none is skipped, and a failed request is dropped, each with one line
// to stderr naming the endpoint and the reason, never a key. Endpoints go in
// name order, so the lines do. The request is model.Discover's: 2 s, no redirect;
// with offline on it goes over the guarded transport (offlineFetch).
// Ids that model.ValidDiscoveredID refuses are left out, with one stderr line per
// endpoint that sent any (skippedIDsLine), as /model leaves them out.
func discoverEndpoints(ctx context.Context, stderr io.Writer, cfg config.Config, getenv func(string) string) map[string][]string {
	names := make([]string, 0, len(cfg.Provider.Endpoints))
	for name, ep := range cfg.Provider.Endpoints {
		// Offline mode asks no remote endpoint, and prints nothing about it:
		// its configured row is still listed, with no discovered rows.
		if ep.Discover && config.MayCallEndpoint(cfg.Provider.Offline, ep) {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	var fetch model.DiscoveryFetch = model.Discover
	if cfg.Provider.Offline {
		fetch = offlineFetch()
	}
	found := make(map[string][]string)
	for _, name := range names {
		ep := cfg.Provider.Endpoints[name]
		key, _ := ep.ResolveKey(getenv)
		if ep.NeedsKey() && key == "" {
			_, _ = fmt.Fprintf(stderr, "kirsch: models: endpoint %q: discovery skipped: no API key (set KIRSCH_%s or %s)\n",
				name, ep.APIKeyEnv, ep.APIKeyEnv)
			continue
		}
		ids, err := fetch(ctx, ep.BaseURL, key)
		if err != nil {
			_, _ = fmt.Fprint(stderr, discoveryFailedLine(name, err))
			continue
		}
		// The same rule the /model picker applies, so both list the same ids.
		kept, skipped := model.FilterDiscoveredIDs(ids)
		if skipped > 0 {
			_, _ = fmt.Fprint(stderr, skippedIDsLine(name, skipped))
		}
		found[name] = kept
	}
	return found
}

// skippedIDsLine is the stderr line, newline included, for an endpoint some of
// whose discovered ids were left out (model.FilterDiscoveredIDs). It holds only
// the endpoint name (config text, quoted by %q as in discoveryFailedLine), a count
// and a fixed reason, never an id.
func skippedIDsLine(name string, n int) string {
	return fmt.Sprintf("kirsch: models: endpoint %q: skipped %d model ids: %s\n", name, n, model.SkippedIDsReason)
}

// discoveryFailedLine is the stderr line, newline included, for a discovery
// request that failed. The error text can carry text from the server, so it goes
// through visible and cannot rewrite the terminal.
func discoveryFailedLine(name string, err error) string {
	return fmt.Sprintf("kirsch: models: endpoint %q: discovery failed: %s\n", name, visible(err.Error()))
}

// pricingText is the PRICING column: the pricing kind, "(unverified)" appended
// when the row says so, and "unknown (not in catalog)" for a model with no row.
func pricingText(r modelRow) string {
	if !r.Known {
		return r.Pricing + " (not in catalog)"
	}
	if r.Unverified {
		return r.Pricing + " (unverified)"
	}
	return r.Pricing
}

// runModels implements `kirsch models`. It loads the global config and the model
// catalog from the paths derived from xdgConfigHome and home, validates the
// config, and writes the rows to stdout as an aligned table, or as indented JSON
// when asJSON is set. It never detects a workspace, so it works outside a
// repository. A load or validation error, or an error from modelRows, is
// returned unchanged.
//
// For each endpoint with discover = true it also asks the server for its models
// (discoverEndpoints, key read through getenv) and lists the ids that differ
// from the configured model as extra rows. A discovery problem never fails the
// command: it is one line per endpoint on stderr, the configured rows still
// print and the error is nil. With offline set (--offline, or [provider]
// offline = true) discovery skips every endpoint whose base_url is not loopback,
// silently; the configured rows of those endpoints are still listed, because the
// table and the JSON have no column to mark them and the shape does not change.
func runModels(stdout, stderr io.Writer, asJSON, offline bool, xdgConfigHome, home string, getenv func(string) string) error {
	cfg, _, err := config.Load(config.Options{
		GlobalPath: config.GlobalPath(xdgConfigHome, home),
		HomeDir:    home,
	})
	if err != nil {
		return err
	}
	// --offline can only turn offline mode on (config.ApplyFlags).
	config.ApplyFlags(&cfg, &config.Config{Provider: config.ProviderConfig{Offline: offline}})
	if err := cfg.Validate(); err != nil {
		return err
	}
	cat, err := model.Load(config.ModelsPath(xdgConfigHome, home))
	if err != nil {
		return err
	}
	rows, err := modelRows(cfg, cat, discoverEndpoints(context.Background(), stderr, cfg, getenv))
	if err != nil {
		return err
	}

	if asJSON {
		data, err := json.MarshalIndent(rows, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "%s\n", data)
		return err
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ENDPOINT\tMODEL\tWINDOW\tMAX OUTPUT\tPRICING\tROLES")
	for _, r := range rows {
		roles := "-"
		if len(r.Roles) > 0 {
			roles = strings.Join(r.Roles, ", ")
		}
		if r.Discovered {
			roles = discoveredRolesText
		}
		// A discovered id is text from the server: visible quotes one holding a
		// control character, so it cannot move the cursor, fake a row or shift a
		// column. JSON output needs no such step; encoding/json escapes it.
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%s\n",
			r.Endpoint, visible(r.Model), r.ContextWindow, r.MaxOutput, pricingText(r), roles)
	}
	return tw.Flush()
}
