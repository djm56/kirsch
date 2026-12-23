package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/session"
)

// usageWindows is the order `kirsch usage` prints the windows in.
var usageWindows = []string{session.QuotaWindow5h, session.QuotaWindow7d, session.QuotaWindowMonth}

// runUsage prints what each endpoint has used over the 5-hour, 7-day and calendar
// month windows, from the quota ledger, then the lifetime totals from usage.json.
// It is read only: it creates no session, takes no session lock, and writes no file
// (the ledger and usage.json are only read, and a ledger or usage.json that does
// not exist reads as empty). Like `models` it loads the global config and detects
// no workspace, so it runs outside a repository.
//
// An endpoint is listed when the ledger holds a call for it or the config sets a
// quota for it, in name order. Each row is one window: the tokens (input + output
// + cache read + cache write) and the requests (model calls that completed and reported usage, compaction summaries included)
// in it, and, for each quota the endpoint has on that window, the limit, the
// percent used, and "over quota" at 100% or more. The month window starts at local
// midnight on the 1st (loc); now and loc are parameters so a test can fix them.
//
// A config or ledger error is returned; the ledger skips a torn or damaged line.
func runUsage(stdout io.Writer, xdgConfigHome, home string, now time.Time, loc *time.Location) error {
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
	root, err := session.StateRoot(cfg.Session.StorageDir)
	if err != nil {
		return err
	}
	entries, err := session.ReadQuota(root, time.Time{})
	if err != nil {
		return err
	}

	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.Endpoint] = true
	}
	for name := range cfg.Provider.Quotas {
		seen[name] = true
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	slices.Sort(names)

	if len(names) == 0 {
		if _, err := fmt.Fprintln(stdout, "No calls recorded yet."); err != nil {
			return err
		}
	} else {
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ENDPOINT\tWINDOW\tTOKENS\tREQUESTS\tQUOTA")
		for _, name := range names {
			for _, w := range usageWindows {
				sum, err := session.SumQuota(entries, name, w, now, loc)
				if err != nil {
					return err
				}
				// The name is read from the ledger file, so it is shown through
				// visible: a control character in it cannot reach the terminal.
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\n",
					visible(name), w, sum.Tokens, sum.Requests, quotaCell(cfg.Provider.QuotasFor(name), w, sum))
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}

	u, err := session.ReadUsage(root)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "\nLifetime, all endpoints (usage.json): %d tokens (input %d, output %d, cache read %d, cache write %d), cost $%.4f%s\n",
		u.TotalTokens, u.PromptTokens, u.CompletionTokens, u.CacheReadTokens, u.CacheWriteTokens, u.CostUSD,
		unknownCostText(u.CostUnknownTokens))
	return err
}

// quotaCell is the QUOTA cell of one row: for each quota in qs on window, "<limit>
// <unit> (<percent>%)", with " over quota" added at 100% or more, joined by "; ";
// "-" when the window has no quota.
func quotaCell(qs []config.Quota, window string, sum session.QuotaSum) string {
	var parts []string
	for _, q := range qs {
		if q.Window != window {
			continue
		}
		pct := session.QuotaPercent(sum.Of(q.Unit), q.Limit)
		p := fmt.Sprintf("%d %s (%d%%)", q.Limit, q.Unit, pct)
		if pct >= 100 {
			p += " over quota"
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, "; ")
}

// unknownCostText is the suffix for the lifetime cost when some tokens had no
// price (an unknown model or flat pricing): the figure is then a lower bound.
func unknownCostText(tokens int64) string {
	if tokens <= 0 {
		return ""
	}
	return fmt.Sprintf(" (not priced for %d tokens)", tokens)
}
