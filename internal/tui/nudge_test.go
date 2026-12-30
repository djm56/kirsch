package tui

import (
	"strings"
	"testing"
)

// The tests in this file cover the verify-before-done nudge card (m8-d8 step 4d):
// a NudgeMsg becomes one dim notice card, built from facts, cleaned as a single
// line, and nothing else changes.

// TestNudgeCardSanitised (m8-d8 test 16): entry point Update with a NudgeMsg whose
// command holds an escape sequence, a newline, a carriage return and the Unicode
// line and paragraph separators U+2028 and U+2029. None of them reaches the stored
// card or the drawn screen. Control: the raw argv does hold every one of them, so
// the test can see a card that stores its text raw.
func TestNudgeCardSanitised(t *testing.T) {
	// The last element holds a space, so it takes the quoted path (strconv.Quote)
	// with a hostile rune inside the quotes (review 5d S1).
	argv := []string{"go", "test\x1b[31m", "a\nb", "c\rd", "e\u2028f", "g\u2029h", "x y\x1b[31m"}
	raw := strings.Join(argv, " ")
	for _, bad := range []string{"\x1b", "\n", "\r", "\u2028", "\u2029"} {
		if !strings.Contains(raw, bad) {
			t.Fatalf("control: the raw argv does not hold %q", bad)
		}
	}

	m := drive(storeModel(t), NudgeMsg{Reason: "unverified_patches", Patches: 2, Command: argv})
	it := lastOfKind(m, KindNotice)
	if it == nil {
		t.Fatal("no notice card stored")
	}
	for _, bad := range []string{"\x1b", "\n", "\r", "\u2028", "\u2029"} {
		if strings.Contains(it.Notice.Text, bad) {
			t.Errorf("stored card text holds %q: %q", bad, it.Notice.Text)
		}
		// The screen is many rows, so it holds newlines of its own; the card's
		// newline is covered by the stored text above and the joined row below.
		if bad != "\n" && strings.Contains(m.View(), bad) {
			t.Errorf("the drawn screen holds %q", bad)
		}
	}
	if !strings.Contains(it.Notice.Text, "a b c d") {
		t.Errorf("the newline and carriage return did not become spaces: %q", it.Notice.Text)
	}
	// The harmless text beside the hostile characters is kept.
	// The quoted argument shows its escape as visible text, not as the rune.
	for _, want := range []string{"2 patches applied", "Test command: go test", "e·f", "g·h", "\"x y\\x1b[31m\""} {
		if !strings.Contains(it.Notice.Text, want) {
			t.Errorf("card text %q lacks %q", it.Notice.Text, want)
		}
	}
}

// TestNudgeCardText (m8-d8 test 17): the wording in both cases (no command set, a
// command set) and for one patch and many, the argv quoting rule, that the card is
// a notice and is added once, and that the composer and the mode are unchanged.
func TestNudgeCardText(t *testing.T) {
	const tail = "no command has run since the last patch. "
	rows := []struct {
		name string
		msg  NudgeMsg
		want string
	}{
		{"none, one patch", NudgeMsg{Patches: 1}, "1 patch applied; " + tail + "No test command is set ([verify] test_command)."},
		{"none, many patches", NudgeMsg{Patches: 3, Command: []string{}}, "3 patches applied; " + tail + "No test command is set ([verify] test_command)."},
		{"set, one patch", NudgeMsg{Patches: 1, Command: []string{"go", "test", "./..."}}, "1 patch applied; " + tail + "Test command: go test ./..."},
		{"set, many patches", NudgeMsg{Patches: 2, Command: []string{"go", "test", "./..."}}, "2 patches applied; " + tail + "Test command: go test ./..."},
		{"space quoted", NudgeMsg{Patches: 2, Command: []string{"go", "test", "-run", "A B"}}, "2 patches applied; " + tail + `Test command: go test -run "A B"`},
		{"empty shown", NudgeMsg{Patches: 2, Command: []string{"cmd", "", "x"}}, "2 patches applied; " + tail + `Test command: cmd "" x`},
		{"quote and backslash", NudgeMsg{Patches: 2, Command: []string{`a"b`, `c\d`, "e\tf"}}, "2 patches applied; " + tail + `Test command: "a\"b" "c\\d" "e\tf"`},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			before := storeModel(t)
			beforeItems := len(before.tr.Items())
			beforeMode, beforeComp := before.mode(), before.comp.Value()

			m := drive(before, r.msg)
			items := m.tr.Items()
			if len(items) != beforeItems+1 {
				t.Fatalf("items went from %d to %d, want one card added", beforeItems, len(items))
			}
			last := items[len(items)-1]
			if last.Kind != KindNotice || last.Notice == nil {
				t.Fatalf("the card is kind %v, want a notice", last.Kind)
			}
			if last.Notice.Text != r.want {
				t.Errorf("card text = %q\nwant        %q", last.Notice.Text, r.want)
			}
			if m.mode() != beforeMode || m.comp.Value() != beforeComp {
				t.Errorf("mode or composer changed: mode %v -> %v, composer %q -> %q",
					beforeMode, m.mode(), beforeComp, m.comp.Value())
			}
			// It is shown exactly once on the screen: the text is one line of the view.
			if n := strings.Count(m.View(), "applied; no command has run"); n != 1 {
				t.Errorf("the card is drawn %d times, want 1", n)
			}
			// A statement of facts: no second-person instruction.
			lower := strings.ToLower(last.Notice.Text)
			for _, word := range []string{"ask me", "you ", "please", "should", "run it"} {
				if strings.Contains(lower, word) {
					t.Errorf("card text holds the instruction %q: %q", word, last.Notice.Text)
				}
			}
		})
	}
}
