package session

// Tests for m8-d4 step B: the patch_proposed event, its validation, the caps,
// LoadProposals, and how Resume, repair, HoldsNoTurns and HoldsOnlyChoices treat
// the line. Every fixture lives in t.TempDir().

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/agent"
)

// diffHash returns the lowercase hex SHA-256 of diff.
func diffHash(diff string) string {
	sum := sha256.Sum256([]byte(diff))
	return hex.EncodeToString(sum[:])
}

// sampleProposal returns a valid Proposal numbered n that carries diff, with its
// size and hash set. It touches a modified file and a renamed one.
func sampleProposal(n int, diff string) Proposal {
	return Proposal{
		N:           n,
		Call:        "toolu_01",
		Description: "Add a test for X",
		Paths:       []string{"a.go", "dir/b.go"},
		Ops:         []string{"modify", "rename"},
		OldPaths:    []string{"", "dir/old.go"},
		AfterSHA256: []string{testSum, testSum},
		Added:       2,
		Removed:     1,
		Moves:       []string{"a.go hunk 1 applied at old line 4 (declared 2, offset +2)"},
		Diff:        diff,
		DiffBytes:   len(diff),
		DiffSHA256:  diffHash(diff),
	}
}

// proposalLine builds a hand-written patch_proposed line, with no validation, so a
// test can break the rules RecordPatchProposed enforces.
func proposalLine(t *testing.T, p Proposal) string {
	t.Helper()
	return eventJSONLine(t, patchProposedEvent{
		baseEvent: baseEvent{Version: eventVersion, Type: eventTypePatchProposed},
		Proposal:  p,
	})
}

// fileSize returns the size of the file at path.
func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// TestRecordPatchProposedRefusesBadInput: entry point Store.RecordPatchProposed,
// through validateProposal. Each rule of the design note's section 9 refuses its
// input with ErrInvalidProposal and writes nothing, and a valid proposal passes
// as the control.
func TestRecordPatchProposedRefusesBadInput(t *testing.T) {
	bigDiff := strings.Repeat("x", MaxProposedDiffBytes+1)
	cases := []struct {
		name   string
		mutate func(p *Proposal)
	}{
		{"n zero", func(p *Proposal) { p.N = 0 }},
		{"n negative", func(p *Proposal) { p.N = -3 }},
		{"ops shorter", func(p *Proposal) { p.Ops = p.Ops[:1] }},
		{"old_paths shorter", func(p *Proposal) { p.OldPaths = p.OldPaths[:1] }},
		{"after_sha256 longer", func(p *Proposal) { p.AfterSHA256 = append(p.AfterSHA256, testSum) }},
		{"no changes", func(p *Proposal) { p.Paths, p.Ops, p.OldPaths, p.AfterSHA256 = nil, nil, nil, nil }},
		{"101 changes", func(p *Proposal) {
			p.Paths, p.Ops, p.OldPaths, p.AfterSHA256 = nil, nil, nil, nil
			for i := 0; i <= MaxProposalFiles; i++ {
				p.Paths = append(p.Paths, "f"+string(rune('a'+i%26))+strings.Repeat("x", i))
				p.Ops = append(p.Ops, "modify")
				p.OldPaths = append(p.OldPaths, "")
				p.AfterSHA256 = append(p.AfterSHA256, testSum)
			}
		}},
		{"empty path", func(p *Proposal) { p.Paths[0] = "" }},
		{"absolute path", func(p *Proposal) { p.Paths[0] = "/etc/passwd" }},
		{"dot-dot path", func(p *Proposal) { p.Paths[0] = "../outside.go" }},
		{"dot-dot element", func(p *Proposal) { p.Paths[0] = "a/../../b.go" }},
		{"backslash path", func(p *Proposal) { p.Paths[0] = `a\b.go` }},
		{"control character in path", func(p *Proposal) { p.Paths[0] = "a\x1b[31m.go" }},
		{"unclean path", func(p *Proposal) { p.Paths[0] = "a//b.go" }},
		{"dot-slash path", func(p *Proposal) { p.Paths[0] = "./a.go" }},
		{"bad op", func(p *Proposal) { p.Ops[0] = "chmod" }},
		{"empty op", func(p *Proposal) { p.Ops[0] = "" }},
		{"rename with no source", func(p *Proposal) { p.OldPaths[1] = "" }},
		{"source on a modify", func(p *Proposal) { p.OldPaths[0] = "x.go" }},
		{"unclean rename source", func(p *Proposal) { p.OldPaths[1] = "dir/../old.go" }},
		{"hash uppercase", func(p *Proposal) { p.AfterSHA256[0] = strings.ToUpper(testSum) }},
		{"hash short", func(p *Proposal) { p.AfterSHA256[0] = testSum[:63] }},
		{"hash empty on a modify", func(p *Proposal) { p.AfterSHA256[0] = "" }},
		{"hash on a delete", func(p *Proposal) { p.Ops[0] = "delete" }},
		{"negative added", func(p *Proposal) { p.Added = -1 }},
		{"negative removed", func(p *Proposal) { p.Removed = -1 }},
		{"diff_bytes too small", func(p *Proposal) { p.DiffBytes-- }},
		{"diff_bytes too large", func(p *Proposal) { p.DiffBytes++ }},
		{"diff_sha256 wrong", func(p *Proposal) { p.DiffSHA256 = testSum }},
		{"diff_sha256 empty", func(p *Proposal) { p.DiffSHA256 = "" }},
		{"diff changed after hashing", func(p *Proposal) { p.Diff += "x"; p.DiffBytes++ }},
		{"overlap is n", func(p *Proposal) { p.N = 2; p.Overlaps = []int{2} }},
		{"overlap is a later number", func(p *Proposal) { p.N = 2; p.Overlaps = []int{1, 3} }},
		{"overlap is zero", func(p *Proposal) { p.N = 2; p.Overlaps = []int{0} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, path := openTestStore(t)
			p := sampleProposal(1, "diff --git a/a.go b/a.go\n+x\n")
			tc.mutate(&p)
			err := s.RecordPatchProposed(p)
			if !errors.Is(err, ErrInvalidProposal) {
				t.Fatalf("RecordPatchProposed = %v, want ErrInvalidProposal", err)
			}
			if err := s.Flush(); err != nil {
				t.Fatal(err)
			}
			if n := fileSize(t, path); n != 0 {
				t.Errorf("a refused proposal wrote %d bytes", n)
			}
		})
	}

	t.Run("diff over the cap", func(t *testing.T) {
		s, path := openTestStore(t)
		err := s.RecordPatchProposed(sampleProposal(1, bigDiff))
		if !errors.Is(err, ErrInvalidProposal) || !errors.Is(err, ErrProposalTooLarge) {
			t.Fatalf("RecordPatchProposed = %v, want ErrInvalidProposal and ErrProposalTooLarge", err)
		}
		if n := fileSize(t, path); n != 0 {
			t.Errorf("a refused proposal wrote %d bytes", n)
		}
	})

	t.Run("line over MaxProposalLineBytes", func(t *testing.T) {
		// A diff of exactly the cap passes the diff rule, but each control
		// character is six bytes in JSON, so the line is far past its own cap.
		s, path := openTestStore(t)
		err := s.RecordPatchProposed(sampleProposal(1, strings.Repeat("\x01", MaxProposedDiffBytes)))
		if !errors.Is(err, ErrProposalTooLarge) || errors.Is(err, ErrInvalidProposal) {
			t.Fatalf("RecordPatchProposed = %v, want ErrProposalTooLarge alone", err)
		}
		if n := fileSize(t, path); n != 0 {
			t.Errorf("a refused proposal wrote %d bytes", n)
		}
	})

	t.Run("control: a diff of exactly the cap is accepted", func(t *testing.T) {
		s, _ := openTestStore(t)
		if err := s.RecordPatchProposed(sampleProposal(1, strings.Repeat("x", MaxProposedDiffBytes))); err != nil {
			t.Fatalf("RecordPatchProposed of a diff of exactly the cap: %v", err)
		}
	})

	t.Run("control: a delete with no hash, an overlap and a plain proposal", func(t *testing.T) {
		s, _ := openTestStore(t)
		if err := s.RecordPatchProposed(sampleProposal(1, "d1\n")); err != nil {
			t.Fatal(err)
		}
		p := sampleProposal(2, "d2\n")
		p.Ops[0], p.AfterSHA256[0] = "delete", ""
		p.Overlaps = []int{1}
		if err := s.RecordPatchProposed(p); err != nil {
			t.Fatalf("a valid proposal with a delete and an overlap: %v", err)
		}
	})
}

// TestRecordPatchProposedFlushesAndReturnsErrors: entry point
// Store.RecordPatchProposed. The line is on disk when the call returns, with no
// Flush or Close by the test, because the caller reports the patch as proposed
// right after. A closed store returns ErrClosed and writes nothing.
func TestRecordPatchProposedFlushesAndReturnsErrors(t *testing.T) {
	s, path := openTestStore(t)
	want := sampleProposal(1, "diff --git a/a.go b/a.go\n+<b> && \"q\"\n")
	if err := s.RecordPatchProposed(want); err != nil {
		t.Fatalf("RecordPatchProposed: %v", err)
	}
	// The store's cadence is an hour, so only the explicit flush inside the call
	// can have put the line on disk.
	got, err := LoadProposals(path)
	if err != nil {
		t.Fatalf("LoadProposals: %v", err)
	}
	if len(got) != 1 || got[0].N != 1 || got[0].Diff != want.Diff || got[0].Paths[1] != "dir/b.go" {
		t.Fatalf("proposals = %+v, want the one that was recorded, on disk with no Flush by the test", got)
	}

	size := fileSize(t, path)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.RecordPatchProposed(sampleProposal(2, "late\n")); !errors.Is(err, ErrClosed) {
		t.Errorf("RecordPatchProposed on a closed store = %v, want ErrClosed", err)
	}
	if n := fileSize(t, path); n != size {
		t.Errorf("a closed store wrote: size %d, was %d", n, size)
	}
}

// TestRecordPatchProposedRoundTrip: entry points RecordPatchProposed and
// LoadProposals. Every field, including a diff full of <, > and & and a
// multi-byte character, comes back as it went in, and the line is not HTML
// escaped, so a diff takes no six-byte escapes.
func TestRecordPatchProposedRoundTrip(t *testing.T) {
	s, path := openTestStore(t)
	diff := "--- a\r\n+++ b\r\n+if a < b && c > d { \"é\" }\n"
	first := sampleProposal(1, "d1\n")
	second := sampleProposal(3, diff)
	second.Overlaps = []int{1}
	second.Moves = nil
	second.Call = ""
	second.Description = ""
	for _, p := range []Proposal{first, second} {
		if err := s.RecordPatchProposed(p); err != nil {
			t.Fatalf("RecordPatchProposed(%d): %v", p.N, err)
		}
	}
	got, err := LoadProposals(path)
	if err != nil {
		t.Fatalf("LoadProposals: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d proposals, want 2", len(got))
	}
	if got[1].N != 3 || got[1].Diff != diff || len(got[1].Overlaps) != 1 || got[1].Overlaps[0] != 1 || got[1].Moves != nil {
		t.Errorf("second proposal = %+v, want it back as written", got[1])
	}
	if got[0].Description != "Add a test for X" || got[0].Call != "toolu_01" || len(got[0].Moves) != 1 {
		t.Errorf("first proposal = %+v, want it back as written", got[0])
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `\u003c`) || strings.Contains(string(raw), `\u0026`) {
		t.Errorf("the line is HTML escaped: %s", raw)
	}
	if !strings.HasPrefix(string(raw), `{"v":1,"type":"patch_proposed","n":1,`) {
		t.Errorf("line does not start with the base fields: %.60s", raw)
	}
}

// TestRecordPatchProposedCaps: entry point Store.RecordPatchProposed. A Store
// refuses a proposal past 256 of them, one that would take the diffs past 8 MiB
// (the sum may equal the cap), and a number that does not go up. A refusal writes
// nothing and keeps nothing: a refused number can be used again.
func TestRecordPatchProposedCaps(t *testing.T) {
	t.Run("proposal count", func(t *testing.T) {
		s, path := openTestStore(t)
		for n := 1; n <= MaxProposals; n++ {
			if err := s.RecordPatchProposed(sampleProposal(n, "d\n")); err != nil {
				t.Fatalf("proposal %d: %v", n, err)
			}
		}
		size := fileSize(t, path)
		err := s.RecordPatchProposed(sampleProposal(MaxProposals+1, "d\n"))
		if !errors.Is(err, ErrProposalLimit) {
			t.Fatalf("proposal %d = %v, want ErrProposalLimit", MaxProposals+1, err)
		}
		if n := fileSize(t, path); n != size {
			t.Errorf("a refused proposal wrote %d bytes", n-size)
		}
		got, err := LoadProposals(path)
		if err != nil || len(got) != MaxProposals {
			t.Errorf("LoadProposals = %d proposals, %v; want %d", len(got), err, MaxProposals)
		}
	})

	t.Run("total diff bytes", func(t *testing.T) {
		s, path := openTestStore(t)
		const chunk = 200 << 10
		n := 0
		for total := 0; total+chunk <= MaxProposedTotalBytes; total += chunk {
			n++
			if err := s.RecordPatchProposed(sampleProposal(n, strings.Repeat("x", chunk))); err != nil {
				t.Fatalf("proposal %d: %v", n, err)
			}
		}
		recorded := n * chunk
		left := MaxProposedTotalBytes - recorded

		// One byte too many is refused and writes nothing ...
		size := fileSize(t, path)
		err := s.RecordPatchProposed(sampleProposal(n+1, strings.Repeat("x", left+1)))
		if !errors.Is(err, ErrProposalLimit) {
			t.Fatalf("a diff one byte past the total = %v, want ErrProposalLimit", err)
		}
		if got := fileSize(t, path); got != size {
			t.Errorf("a refused proposal wrote %d bytes", got-size)
		}
		// ... and the refused number is still free, so exactly the cap is accepted.
		if err := s.RecordPatchProposed(sampleProposal(n+1, strings.Repeat("x", left))); err != nil {
			t.Fatalf("a diff that brings the total to exactly the cap: %v", err)
		}
		if err := s.RecordPatchProposed(sampleProposal(n+2, "x")); !errors.Is(err, ErrProposalLimit) {
			t.Errorf("one byte after the total is full = %v, want ErrProposalLimit", err)
		}
	})

	t.Run("number must go up", func(t *testing.T) {
		s, _ := openTestStore(t)
		// An invalid proposal does not use up its number.
		bad := sampleProposal(1, "d\n")
		bad.DiffSHA256 = testSum
		if err := s.RecordPatchProposed(bad); !errors.Is(err, ErrInvalidProposal) {
			t.Fatal(err)
		}
		if err := s.RecordPatchProposed(sampleProposal(2, "d\n")); err != nil {
			t.Fatal(err)
		}
		for _, n := range []int{2, 1} {
			if err := s.RecordPatchProposed(sampleProposal(n, "d\n")); !errors.Is(err, ErrInvalidProposal) {
				t.Errorf("proposal %d after 2 = %v, want ErrInvalidProposal", n, err)
			}
		}
		if err := s.RecordPatchProposed(sampleProposal(5, "d\n")); err != nil {
			t.Errorf("proposal 5 after 2 (a gap is allowed): %v", err)
		}
	})
}

// TestLoadProposalsLongLines: entry point LoadProposals. A 2 MiB tool.completed
// line before, between and after proposals does not stop the read.
func TestLoadProposalsLongLines(t *testing.T) {
	big := func(id string) string {
		return logLine(t, map[string]any{
			"v": 1, "type": "tool.completed", "id": id, "tool": "read_file", "ok": true,
			"content": strings.Repeat("y", 2<<20),
		})
	}
	path := writeLog(t,
		lineModel,
		big("a"),
		proposalLine(t, sampleProposal(1, "d1\n")),
		big("b"),
		proposalLine(t, sampleProposal(2, strings.Repeat("z", MaxProposedDiffBytes))),
		big("c"),
	)
	got, err := LoadProposals(path)
	if err != nil {
		t.Fatalf("LoadProposals: %v", err)
	}
	if len(got) != 2 || got[0].N != 1 || got[1].N != 2 || len(got[1].Diff) != MaxProposedDiffBytes {
		t.Errorf("got %d proposals, want n=1 and n=2 with a cap-sized second diff", len(got))
	}
}

// TestLoadProposalsRejectsContradictions: entry point LoadProposals. A record
// that contradicts the rest, or breaks a rule of validateProposal, is an error
// wrapping ErrMalformedSession; a torn last line only ends the log.
func TestLoadProposalsRejectsContradictions(t *testing.T) {
	p1 := sampleProposal(1, "d1\n")
	badHash := sampleProposal(2, "d2\n")
	badHash.DiffSHA256 = testSum
	laterOverlap := sampleProposal(2, "d2\n")
	laterOverlap.Overlaps = []int{3}
	badPath := sampleProposal(2, "d2\n")
	badPath.Paths[0] = "../x.go"
	badLen := sampleProposal(2, "d2\n")
	badLen.DiffBytes = 99

	cases := []struct {
		name  string
		lines []string
	}{
		{"number repeated", []string{proposalLine(t, p1), proposalLine(t, sampleProposal(1, "again\n"))}},
		{"number goes down", []string{proposalLine(t, sampleProposal(2, "d\n")), proposalLine(t, p1)}},
		{"hash does not match the diff", []string{proposalLine(t, p1), proposalLine(t, badHash)}},
		{"overlap names a later number", []string{proposalLine(t, p1), proposalLine(t, laterOverlap)}},
		{"entry fails validation", []string{proposalLine(t, p1), proposalLine(t, badPath)}},
		{"diff_bytes is not the length", []string{proposalLine(t, p1), proposalLine(t, badLen)}},
		{"diff over the cap", []string{proposalLine(t, sampleProposal(1, strings.Repeat("x", MaxProposedDiffBytes+1)))}},
		{"a field of the wrong type", []string{`{"v":1,"type":"patch_proposed","n":"one"}` + "\n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadProposals(writeLog(t, tc.lines...))
			if !errors.Is(err, ErrMalformedSession) {
				t.Errorf("LoadProposals = %d proposals, %v; want an error wrapping ErrMalformedSession", len(got), err)
			}
		})
	}

	t.Run("control: torn last line ends the log", func(t *testing.T) {
		got, err := LoadProposals(writeLog(t, proposalLine(t, p1), `{"v":1,"type":"patch_pro`))
		if err != nil || len(got) != 1 {
			t.Errorf("LoadProposals = %d proposals, %v; want the one proposal before the torn line", len(got), err)
		}
	})
	t.Run("control: a missing file is an error", func(t *testing.T) {
		if _, err := LoadProposals(t.TempDir() + "/missing.jsonl"); err == nil {
			t.Error("LoadProposals of a missing file returned no error")
		}
	})
}

// TestResumeIgnoresPatchProposed: entry points Resume and New (repair). A session
// holding proposals resumes to the same conversation as the same session without
// them, the line's version stays 1, and opening a file whose last line is torn
// keeps the proposal before it.
func TestResumeIgnoresPatchProposed(t *testing.T) {
	write := func(withProposals bool) string {
		s, path := openTestStore(t)
		s.Record(agent.RecordAppend, userText("hello"))
		if withProposals {
			if err := s.RecordPatchProposed(sampleProposal(1, "d1\n")); err != nil {
				t.Fatal(err)
			}
		}
		s.Record(agent.RecordAppend, assistantText("done"))
		if withProposals {
			if err := s.RecordPatchProposed(sampleProposal(2, "d2\n")); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	with, without := write(true), write(false)

	convWith, transWith, err := Resume(with)
	if err != nil {
		t.Fatalf("Resume with proposals: %v", err)
	}
	convWithout, transWithout, err := Resume(without)
	if err != nil {
		t.Fatalf("Resume without proposals: %v", err)
	}
	if len(transWith.Messages) != 2 || len(transWith.Messages) != len(transWithout.Messages) {
		t.Errorf("transcripts hold %d and %d messages, want 2 and 2", len(transWith.Messages), len(transWithout.Messages))
	}
	if !reflect.DeepEqual(convWith.Messages, convWithout.Messages) {
		t.Errorf("conversations differ:\n with    %+v\n without %+v", convWith.Messages, convWithout.Messages)
	}

	for _, line := range readLines(t, with) {
		if line["type"] == "patch_proposed" && line["v"] != float64(1) {
			t.Errorf("patch_proposed line has v = %v, want 1", line["v"])
		}
	}

	// Repair copies the line through and cuts only the torn tail.
	raw, err := os.ReadFile(with)
	if err != nil {
		t.Fatal(err)
	}
	torn := writeLog(t, string(raw), `{"v":1,"type":"user.mes`)
	s, err := New(torn, WithCadence(1<<40))
	if err != nil {
		t.Fatalf("New on a torn file: %v", err)
	}
	if !s.Recovered() {
		t.Error("the torn file was not reported as repaired")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadProposals(torn); err != nil || len(got) != 2 {
		t.Errorf("after repair LoadProposals = %d proposals, %v; want both", len(got), err)
	}
}

// TestHoldsNoTurnsCountsProposals: entry points HoldsNoTurns and HoldsOnlyChoices.
// A file with only model_changed and patch_proposed lines holds turns, so a
// caller keeps it, as for a checkpoint line; the same file without the proposal
// is the control.
func TestHoldsNoTurnsCountsProposals(t *testing.T) {
	path := writeLog(t, lineModel, proposalLine(t, sampleProposal(1, "d\n")))
	if none, err := HoldsNoTurns(path); err != nil || none {
		t.Errorf("HoldsNoTurns = %v, %v; want false", none, err)
	}
	if only, err := HoldsOnlyChoices(path); err != nil || only {
		t.Errorf("HoldsOnlyChoices = %v, %v; want false", only, err)
	}

	control := writeLog(t, lineModel)
	if none, err := HoldsNoTurns(control); err != nil || !none {
		t.Errorf("control: HoldsNoTurns = %v, %v; want true", none, err)
	}
	if only, err := HoldsOnlyChoices(control); err != nil || !only {
		t.Errorf("control: HoldsOnlyChoices = %v, %v; want true", only, err)
	}
}
