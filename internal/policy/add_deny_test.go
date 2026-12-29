package policy

import (
	"sync"
	"testing"
)

// mustParseDeny parses entries with ParseDeny and fails the test on a refusal.
func mustParseDeny(t *testing.T, entries ...string) []DenyEntry {
	t.Helper()
	accepted, refused := ParseDeny(entries)
	if len(refused) != 0 {
		t.Fatalf("ParseDeny refused %v", refused)
	}
	return accepted
}

// TestAddDenyAppendsAndRefuses: AddDeny makes a command refused that was not
// before, and keeps the entries WithDeny set.
func TestAddDenyAppendsAndRefuses(t *testing.T) {
	p := New(false, false, false).WithDeny(mustParseDeny(t, "git push *")...)
	push := []string{"git", "push", "origin"}
	curl := []string{"curl", "https://example.invalid"}
	if d, _ := p.ForCommand(curl); d == DecisionDeny {
		t.Fatalf("curl is denied before AddDeny")
	}

	p.AddDeny(mustParseDeny(t, "curl *")...)

	if d, reason := p.ForCommand(curl); d != DecisionDeny {
		t.Errorf("curl after AddDeny: %v (%s), want deny", d, reason)
	}
	if d, _ := p.ForCommand(push); d != DecisionDeny {
		t.Errorf("the WithDeny entry was lost: %v, want deny", d)
	}
}

// TestAddDenyNoEntriesAndCopy: an empty call changes nothing, and the caller
// may reuse its slice afterwards.
func TestAddDenyNoEntriesAndCopy(t *testing.T) {
	p := New(false, false, false)
	p.AddDeny()
	if len(p.deny) != 0 {
		t.Errorf("deny = %v after an empty AddDeny", p.deny)
	}

	entries := mustParseDeny(t, "rm *")
	p.AddDeny(entries...)
	entries[0] = mustParseDeny(t, "ls")[0] // overwrite the caller's copy
	if d, _ := p.ForCommand([]string{"rm", "-r", "x"}); d != DecisionDeny {
		t.Errorf("rm after the caller reused its slice: %v, want deny", d)
	}
	if d, _ := p.ForCommand([]string{"ls"}); d == DecisionDeny {
		t.Error("ls is denied: AddDeny kept the caller's slice")
	}
}

// TestWithDenyStillReplaces: WithDeny keeps its replace behaviour, so a caller
// that wants to keep earlier entries passes them all in one call.
func TestWithDenyStillReplaces(t *testing.T) {
	p := New(false, false, false).WithDeny(mustParseDeny(t, "git push *")...)
	p.AddDeny(mustParseDeny(t, "curl *")...)
	p.WithDeny(mustParseDeny(t, "rm *")...)
	if d, _ := p.ForCommand([]string{"curl", "x"}); d == DecisionDeny {
		t.Error("curl still denied after WithDeny replaced the list")
	}
	if d, _ := p.ForCommand([]string{"rm", "x"}); d != DecisionDeny {
		t.Errorf("rm after WithDeny: %v, want deny", d)
	}
}

// TestAddDenyRacesDecisions runs AddDeny against ForCommand from many
// goroutines. It is meaningful under -race: before AddDeny took the lock and
// denied read under it, this was a data race on the deny slice. Afterwards every
// added entry refuses its command.
func TestAddDenyRacesDecisions(t *testing.T) {
	p := New(false, false, false)
	const adders, readers, perAdder = 4, 4, 50
	// Parsed here: Fatalf must not be called from the goroutines below.
	entry := mustParseDeny(t, "blocked *")

	var wg sync.WaitGroup
	for a := 0; a < adders; a++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perAdder; i++ {
				p.AddDeny(entry...)
			}
		}()
	}
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perAdder*4; i++ {
				p.ForCommand([]string{"blocked", "x"})
				p.ForCommand([]string{"ls"})
			}
		}()
	}
	wg.Wait()

	if d, _ := p.ForCommand([]string{"blocked", "x"}); d != DecisionDeny {
		t.Errorf("blocked after the race: %v, want deny", d)
	}
	p.mu.RLock()
	n := len(p.deny)
	p.mu.RUnlock()
	if n != adders*perAdder {
		t.Errorf("len(deny) = %d, want %d: an entry was lost", n, adders*perAdder)
	}
}
