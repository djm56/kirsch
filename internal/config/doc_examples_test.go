package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This file proves the worked examples in the docs load. It reads every fenced
// ```toml block from the three wiki pages (doc/wiki/Configuration.md,
// Command-approvals.md, Patch-approval.md), from doc/hooks.md, from the wiki
// page doc/wiki/Hooks.md and from the "Common setups" section of
// doc/configuration.md, and loads each through Load, the real loader, in the
// layer the block's first line names.
//
// The conventions a block must follow:
//   - Line 1 is the layer comment, exactly "# ~/.config/kirsch/config.toml" (the
//     global file) or "# <workspace>/.kirsch/config.toml" (the project file), the
//     convention doc/configuration.md already uses. A block with no layer comment
//     fails the test: there is no way to skip one silently.
//   - Line 2 may carry one marker comment:
//     "# needs trust": the block holds values a project file applies only after
//     `kirsch trust`. Loaded as trusted it must give no warning; loaded untrusted
//     every warning it gives must tell the reader to run kirsch trust.
//     "# invalid example": the block is deliberately wrong, to show a refusal or a
//     warning. It must give at least one warning or an error, so the marker cannot
//     hide a block that quietly became valid. The check needs only one warning,
//     so an invalid block holds one bad value: with several, the others would
//     keep it passing after one of them stopped being refused.
//   - A block with no marker must load with no warning and no error, in both trust
//     states, and the merged config must pass Validate.
//
// No warning is filtered out: the only allowance is the "kirsch trust" test for a
// "# needs trust" block, and the marker is what states that on purpose.

const (
	layerGlobal  = "# ~/.config/kirsch/config.toml"
	layerProject = "# <workspace>/.kirsch/config.toml"
	markTrust    = "# needs trust"
	markInvalid  = "# invalid example"
)

// docBlock is one fenced toml block taken from a doc page.
type docBlock struct {
	file    string // page name, for messages
	line    int    // 1-based line of the opening fence
	body    string // the block's text, fences excluded
	project bool   // layer: true for the project file, false for the global one
	trust   bool   // marked "# needs trust"
	invalid bool   // marked "# invalid example"
}

// extractTOMLBlocks returns the body of every ```toml fenced block in text, with
// the 1-based line number of its opening fence. A block that is never closed is
// an error: the rest of the page would be read as TOML.
func extractTOMLBlocks(text string) (bodies []string, lines []int, err error) {
	var cur []string
	start := 0
	for i, l := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(l)
		switch {
		case start == 0 && trimmed == "```toml":
			start, cur = i+1, nil
		case start != 0 && trimmed == "```":
			bodies = append(bodies, strings.Join(cur, "\n")+"\n")
			lines = append(lines, start)
			start = 0
		case start != 0:
			cur = append(cur, l)
		}
	}
	if start != 0 {
		return nil, nil, fmt.Errorf("the toml block opened on line %d is never closed", start)
	}
	return bodies, lines, nil
}

// parseDocBlock reads the layer comment and the markers off a block. It returns
// an error for a block with no layer comment, or with a marker it does not know.
func parseDocBlock(file string, line int, body string) (docBlock, error) {
	b := docBlock{file: file, line: line, body: body}
	rows := strings.Split(body, "\n")
	switch strings.TrimSpace(rows[0]) {
	case layerGlobal:
	case layerProject:
		b.project = true
	default:
		return b, fmt.Errorf("first line is %q, want %q or %q (the layer the example belongs in)", rows[0], layerGlobal, layerProject)
	}
	for _, r := range rows[1:] {
		switch strings.TrimSpace(r) {
		case markTrust:
			b.trust = true
			continue
		case markInvalid:
			b.invalid = true
			continue
		}
		break // the markers are the comment lines straight after the layer line
	}
	if b.trust && !b.project {
		return b, fmt.Errorf("%q is a project-file marker, but the layer is the global file", markTrust)
	}
	if b.trust && b.invalid {
		return b, fmt.Errorf("a block cannot carry both %q and %q", markTrust, markInvalid)
	}
	return b, nil
}

// loadDocBlock loads b through Load in its layer and applies ResolveLimits with
// the given trust state, as the start-up code does. It returns the warnings as
// text, and the first error from loading or from Validate.
func loadDocBlock(t *testing.T, b docBlock, trusted bool) (warns []string, err error) {
	t.Helper()
	dir := t.TempDir()
	var o Options
	path := filepath.Join(dir, "config.toml")
	if b.project {
		ws := filepath.Join(dir, "workspace")
		if err := os.MkdirAll(filepath.Join(ws, ".kirsch"), 0o700); err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(ws, ".kirsch", "config.toml")
		o.ProjectPath = path
	} else {
		o.GlobalPath = path
	}
	if err := os.WriteFile(path, []byte(b.body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, ws, err := Load(o)
	for _, w := range ws {
		warns = append(warns, w.String())
	}
	if err != nil {
		return warns, err
	}
	for _, w := range cfg.ResolveLimits(trusted) {
		warns = append(warns, w.String())
	}
	return warns, cfg.Validate()
}

// checkDocBlock applies the rules in the file comment to one block.
func checkDocBlock(t *testing.T, b docBlock) {
	t.Helper()
	switch {
	case b.invalid:
		warns, err := loadDocBlock(t, b, true)
		if err == nil && len(warns) == 0 {
			t.Errorf("marked %q but it loads with no warning and no error", markInvalid)
		}
	case b.trust:
		if warns, err := loadDocBlock(t, b, true); err != nil || len(warns) > 0 {
			t.Errorf("trusted: err=%v warnings=%q, want none", err, warns)
		}
		warns, err := loadDocBlock(t, b, false)
		if err != nil {
			t.Errorf("untrusted: %v", err)
		}
		for _, w := range warns {
			if !strings.Contains(w, "kirsch trust") {
				t.Errorf("untrusted warning does not tell the reader to run kirsch trust: %q", w)
			}
		}
	default:
		for _, trusted := range []bool{true, false} {
			if warns, err := loadDocBlock(t, b, trusted); err != nil || len(warns) > 0 {
				t.Errorf("trusted=%v: err=%v warnings=%q, want none", trusted, err, warns)
			}
		}
	}
}

// commonSetups returns the text of the "## Common setups" section of
// doc/configuration.md: from that heading to the next "## " heading.
func commonSetups(page string) (string, bool) {
	var out []string
	in := false
	for _, l := range strings.Split(page, "\n") {
		if strings.HasPrefix(l, "## ") {
			if in {
				break
			}
			in = strings.TrimSpace(l) == "## Common setups"
			continue
		}
		if in {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n"), in || len(out) > 0
}

// TestDocExamples_Extraction is the control for the test below: the extractor
// finds the blocks it should, a block with no layer comment is an error, the
// markers are read, and a marker that would hide a valid block is caught.
func TestDocExamples_Extraction(t *testing.T) {
	page := "text\n```toml\n" + layerGlobal + "\n[agent]\nmax_tool_rounds = 5\n```\n" +
		"```bash\nkirsch trust\n```\n" +
		"```toml\n" + layerProject + "\n" + markTrust + "\n[agent]\nmax_tool_rounds = 60\n```\n"
	bodies, lines, err := extractTOMLBlocks(page)
	if err != nil || len(bodies) != 2 || lines[0] != 2 || lines[1] != 10 {
		t.Fatalf("extract = %q %v %v, want two blocks at lines 2 and 10", bodies, lines, err)
	}
	if _, _, err := extractTOMLBlocks("```toml\n[a]\n"); err == nil {
		t.Error("an unclosed block was accepted")
	}

	g, err := parseDocBlock("p", 2, bodies[0])
	if err != nil || g.project || g.trust || g.invalid {
		t.Errorf("global block parsed as %+v, %v", g, err)
	}
	p, err := parseDocBlock("p", 9, bodies[1])
	if err != nil || !p.project || !p.trust {
		t.Errorf("project block parsed as %+v, %v", p, err)
	}
	for _, bad := range []string{"[agent]\nmax_tool_rounds = 5\n", "# config.toml\n[agent]\n", "\n"} {
		if _, err := parseDocBlock("p", 1, bad); err == nil {
			t.Errorf("a block with first line %q was accepted", strings.SplitN(bad, "\n", 2)[0])
		}
	}
	if _, err := parseDocBlock("p", 1, layerGlobal+"\n"+markTrust+"\n"); err == nil {
		t.Error("a trust marker on a global block was accepted")
	}

	// Positive controls for loadDocBlock. A valid block loads clean, so
	// checkDocBlock would fail it if it carried "# invalid example"; an
	// out-of-range value gives a warning; a raised limit in a project file gives
	// exactly one warning that names kirsch trust when untrusted.
	valid := docBlock{file: "p", body: layerGlobal + "\n" + markInvalid + "\n[agent]\nmax_tool_rounds = 5\n", invalid: true}
	if warns, err := loadDocBlock(t, valid, true); err != nil || len(warns) != 0 {
		t.Fatalf("control block did not load clean: %v %q", err, warns)
	}
	broken := docBlock{file: "p", body: layerGlobal + "\n[agent]\nmax_tool_rounds = 500\n"}
	if warns, _ := loadDocBlock(t, broken, true); len(warns) == 0 {
		t.Error("an out-of-range value gave no warning, so the test could not catch it")
	}
	untrusted := docBlock{file: "p", project: true, body: layerProject + "\n[agent]\nmax_tool_rounds = 60\n"}
	if warns, _ := loadDocBlock(t, untrusted, false); len(warns) != 1 || !strings.Contains(warns[0], "kirsch trust") {
		t.Errorf("a raised limit untrusted gave %q, want one kirsch trust warning", warns)
	}
}

// TestDocExamples_LoadWithoutWarnings loads every toml example in the wiki pages
// and in the Common setups section of doc/configuration.md through the real
// loader. See the file comment for the rules a block must follow. The minimum
// block counts stop a page from losing its examples without the test noticing.
func TestDocExamples_LoadWithoutWarnings(t *testing.T) {
	root := moduleRoot(t)
	pages := []struct {
		path    string
		section bool // only the "Common setups" section of the page
		min     int  // fewest blocks the page must hold
	}{
		{"doc/configuration.md", true, 8},
		{"doc/wiki/Configuration.md", false, 4},
		{"doc/wiki/Command-approvals.md", false, 8},
		{"doc/wiki/Patch-approval.md", false, 6},
		{"doc/hooks.md", false, 2}, // the project snippet and the one example
		{"doc/wiki/Hooks.md", false, 1},
	}
	for _, pg := range pages {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(pg.path)))
		if err != nil {
			t.Fatalf("read %s: %v", pg.path, err)
		}
		text := string(data)
		if pg.section {
			sec, ok := commonSetups(text)
			if !ok {
				t.Fatalf("%s has no \"## Common setups\" section", pg.path)
			}
			text = sec
		}
		bodies, lines, err := extractTOMLBlocks(text)
		if err != nil {
			t.Fatalf("%s: %v", pg.path, err)
		}
		if len(bodies) < pg.min {
			t.Errorf("%s holds %d toml blocks, want at least %d", pg.path, len(bodies), pg.min)
		}
		t.Logf("%s: %d toml blocks", pg.path, len(bodies))
		for i, body := range bodies {
			name := fmt.Sprintf("%s:%d", pg.path, lines[i])
			if pg.section {
				name = fmt.Sprintf("%s#common-setups:%d", pg.path, i+1)
			}
			b, err := parseDocBlock(pg.path, lines[i], body)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			t.Run(name, func(t *testing.T) { checkDocBlock(t, b) })
		}
	}
}
