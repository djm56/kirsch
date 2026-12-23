package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/djm56/kirsch/internal/session"
)

// These tests call isolatedEnv first, which isolates the environment as
// isolatedEnv describes: the state root is then <HOME>/.local/share/kirsch, in a
// fresh temp directory.

// usageRoot returns the state root `kirsch usage` reads in the isolated
// environment.
func usageRoot(t *testing.T) string {
	t.Helper()
	root, err := session.DefaultStateRoot()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// usageNewYork returns the America/New_York zone, or skips the test.
func usageNewYork(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("America/New_York not available: %v", err)
	}
	return loc
}

// TestUsagePrintsWindowsQuotaAndLifetime writes ledger entries for a configured
// endpoint and an unconfigured one, plus a usage.json, and asserts the exact table:
// the three windows per endpoint, the quota limit and percent where one is set,
// "over quota" at 100% or more, "-" where none is set, and the lifetime line. The
// month window is local: a call at 23:30 on 31 March New York time is in the 7-day
// window but not in April.
func TestUsagePrintsWindowsQuotaAndLifetime(t *testing.T) {
	cfgHome := isolatedEnv(t)
	loc := usageNewYork(t)
	writeUserConfig(t, cfgHome, `
[[provider.opencode.quota]]
window = "5h"
unit = "requests"
limit = 2

[[provider.opencode.quota]]
window = "7d"
unit = "tokens"
limit = 2000

[[provider.opencode.quota]]
window = "month"
unit = "requests"
limit = 4
`)
	root := usageRoot(t)
	now, _ := time.Parse(time.RFC3339, "2026-04-02T12:00:00Z")
	for _, e := range []session.QuotaEntry{
		{Time: now.Add(-3 * 24 * time.Hour), Endpoint: "opencode", Input: 1000},
		{Time: mustTime(t, "2026-04-01T03:30:00Z"), Endpoint: "opencode", Input: 400}, // Mar 31 23:30 in New York
		{Time: now.Add(-2 * time.Hour), Endpoint: "opencode", Input: 300, CacheRead: 200},
		{Time: now.Add(-time.Hour), Endpoint: "opencode", Input: 500, Output: 100},
		{Time: now.Add(-time.Hour), Endpoint: "ghost", Input: 50},
	} {
		if err := session.AppendQuota(root, e, now); err != nil {
			t.Fatal(err)
		}
	}
	var u session.Usage
	u.Add(1000, 200, 30, 40, 1.5, true, now)
	if err := session.WriteUsage(root, &u); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runUsage(&out, cfgHome, os.Getenv("HOME"), now, loc); err != nil {
		t.Fatal(err)
	}

	text := out.String()
	table, lifetime, ok := strings.Cut(text, "\n\n")
	if !ok {
		t.Fatalf("no blank line before the lifetime line: %q", text)
	}
	want := [][]string{
		{"ENDPOINT", "WINDOW", "TOKENS", "REQUESTS", "QUOTA"},
		{"ghost", "5h", "50", "1", "-"},
		{"ghost", "7d", "50", "1", "-"},
		{"ghost", "month", "50", "1", "-"},
		{"opencode", "5h", "1100", "2", "2 requests (100%) over quota"},
		{"opencode", "7d", "2500", "4", "2000 tokens (125%) over quota"},
		{"opencode", "month", "1100", "2", "4 requests (50%)"},
	}
	if got := tableCells(table); !reflect.DeepEqual(got, want) {
		t.Errorf("table = %q\nwant    %q", got, want)
	}
	wantLife := "Lifetime, all endpoints (usage.json): 1270 tokens (input 1000, output 200, cache read 30, cache write 40), cost $1.5000\n"
	if lifetime != wantLife {
		t.Errorf("lifetime = %q, want %q", lifetime, wantLife)
	}
}

// mustTime parses an RFC 3339 time or fails the test.
func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestUsageMatchesSessionTotals: the lifetime line is usage.json's totals, the
// same figures the session totals add up to, and the ledger's tokens for the same
// calls add up to the same number.
func TestUsageMatchesSessionTotals(t *testing.T) {
	cfgHome := isolatedEnv(t)
	root := usageRoot(t)
	now := time.Now()
	var wantTokens int64
	for _, c := range []struct{ in, out, cr, cw int64 }{{100, 20, 0, 5}, {40, 10, 300, 0}} {
		if _, err := session.AddUsage(root, c.in, c.out, c.cr, c.cw, 0, false, now); err != nil {
			t.Fatal(err)
		}
		e := session.QuotaEntry{Endpoint: "opencode", Input: c.in, Output: c.out, CacheRead: c.cr, CacheWrite: c.cw}
		if err := session.AppendQuota(root, e, now); err != nil {
			t.Fatal(err)
		}
		wantTokens += c.in + c.out + c.cr + c.cw
	}

	var out bytes.Buffer
	if err := runUsage(&out, cfgHome, os.Getenv("HOME"), now, time.UTC); err != nil {
		t.Fatal(err)
	}

	cells := tableCells(strings.SplitN(out.String(), "\n\n", 2)[0])
	// The 5h row of opencode: the ledger's tokens equal usage.json's total.
	if row := cells[1]; row[0] != "opencode" || row[1] != "5h" || row[2] != "475" || row[3] != "2" {
		t.Errorf("5h row = %q, want opencode 5h 475 tokens 2 requests", row)
	}
	if wantTokens != 475 {
		t.Fatalf("control: wantTokens = %d", wantTokens)
	}
	if !strings.Contains(out.String(), "usage.json): 475 tokens (input 140, output 30, cache read 300, cache write 5)") {
		t.Errorf("lifetime line does not match the session totals: %q", out.String())
	}
}

// TestUsageEmptyAndReadOnly: with no ledger and no usage.json it says so, prints
// zero lifetime totals, and creates nothing: not the state root, not a lock file,
// not a session.
func TestUsageEmptyAndReadOnly(t *testing.T) {
	isolatedEnv(t)
	root := usageRoot(t)

	var stdout, stderr bytes.Buffer
	if err := run([]string{"usage"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stdout.String(), "No calls recorded yet.\n") {
		t.Errorf("stdout = %q, want it to start with the no-calls line", stdout.String())
	}
	if !strings.Contains(stdout.String(), "Lifetime, all endpoints (usage.json): 0 tokens") {
		t.Errorf("stdout = %q, want zero lifetime totals", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q", stderr.String())
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Errorf("state root exists after `usage` (err = %v): it must write nothing", err)
	}
}

// TestUsageConfiguredEndpointWithNoCalls: an endpoint with a quota and no calls is
// listed with zeros and 0%, so a new quota shows at once.
func TestUsageConfiguredEndpointWithNoCalls(t *testing.T) {
	cfgHome := isolatedEnv(t)
	writeUserConfig(t, cfgHome, "[[provider.anthropic.quota]]\nwindow = \"7d\"\nunit = \"tokens\"\nlimit = 1000\n")

	var out bytes.Buffer
	if err := runUsage(&out, cfgHome, os.Getenv("HOME"), time.Now(), time.UTC); err != nil {
		t.Fatal(err)
	}

	cells := tableCells(strings.SplitN(out.String(), "\n\n", 2)[0])
	want := []string{"anthropic", "7d", "0", "0", "1000 tokens (0%)"}
	if len(cells) != 4 || !reflect.DeepEqual(cells[2], want) {
		t.Errorf("table = %q, want the 7d row %q", cells, want)
	}
}

// TestUsageSkipsDamagedLedgerLines: a torn line does not fail the command.
func TestUsageSkipsDamagedLedgerLines(t *testing.T) {
	isolatedEnv(t)
	root := usageRoot(t)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	body := `{"time":"` + now + `","endpoint":"opencode","input":9,"output":0,"cache_read":0,"cache_write":0}` + "\n" +
		`{"time":"` + now + `","endpoint":"oen` // torn
	if err := os.WriteFile(filepath.Join(root, "quota.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := run([]string{"usage"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "opencode") || strings.Contains(stdout.String(), "oen") {
		t.Errorf("stdout = %q, want the good line's endpoint only", stdout.String())
	}
}

// TestUsageBadConfigAndJSONGuard: a bad quota stops the command with the load
// error, and --json is refused as for every command but models.
func TestUsageBadConfigAndJSONGuard(t *testing.T) {
	cfgHome := isolatedEnv(t)
	writeUserConfig(t, cfgHome, "[[provider.opencode.quota]]\nwindow = \"1h\"\nunit = \"tokens\"\nlimit = 5\n")
	var stdout, stderr bytes.Buffer
	err := run([]string{"usage"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "provider.opencode.quota[0].window") {
		t.Errorf("err = %v, want the quota window error", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}

	err = run([]string{"usage", "--json"}, &stdout, &stderr)
	if err == nil || err.Error() != "--json is only valid with `kirsch models`" {
		t.Errorf("--json err = %v", err)
	}
}

// TestUsageHelpListsTheCommand: the help text names the subcommand.
func TestUsageHelpListsTheCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "kirsch usage") {
		t.Errorf("help does not list `kirsch usage`: %q", stdout.String())
	}
}
