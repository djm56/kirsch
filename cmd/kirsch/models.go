package main

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/model"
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
}

// modelRows returns one row per key of cfg.Provider.Endpoints, sorted by
// endpoint name. Window, output limit and pricing come from cat.Lookup, so a
// model the catalog lacks carries Lookup's fallback figures and Known false.
// Roles come from cfg.Roles(): main, compact and quick are placed through
// model.Roles.Endpoint, which sends an unset compact or quick to the main
// endpoint, and each Fallback entry is placed as "fallback <position>", counting
// from 1. An error from Endpoint is returned with no rows; that branch is
// defensive, because no role in the list passed to Endpoint lacks a case there
// today, and no test reaches it.
func modelRows(cfg config.Config, cat *model.Catalog) ([]modelRow, error) {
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
	}
	return rows, nil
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
func runModels(stdout io.Writer, asJSON bool, xdgConfigHome, home string) error {
	cfg, _, err := config.Load(config.Options{
		GlobalPath: config.GlobalPath(xdgConfigHome, home),
		HomeDir:    home,
	})
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	cat, err := model.Load(config.ModelsPath(xdgConfigHome, home))
	if err != nil {
		return err
	}
	rows, err := modelRows(cfg, cat)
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
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%s\n",
			r.Endpoint, r.Model, r.ContextWindow, r.MaxOutput, pricingText(r), roles)
	}
	return tw.Flush()
}
