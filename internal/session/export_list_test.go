package session

// Tests of ListSessions and its terminal report (m8-d10 design section 7, test
// 12): the table's rows, its limits, its counts of what it hides and skips, and
// the cleaning of every string a row shows.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// exModelTurn returns a finished turn after a model_changed line.
func exModelTurn(t *testing.T, model, prompt string) string {
	t.Helper()
	return exRec(t, "model_changed", "endpoint", "main", "model", model) + strings.Join(exTurn(t, 1, prompt), "")
}

// TestListSessions (test 12): order newest first, the columns, the limit of 20 and
// of 200, the count of older sessions, the entries it skips, the files it hides,
// each STATUS value, a hostile first message, an empty or missing folder, and the
// text of the report. Control: the table with the rows reversed differs.
func TestListSessions(t *testing.T) {
	t.Run("order, columns and the limits", func(t *testing.T) {
		root, ws, dir := exSessionFolder(t)
		for i := 1; i <= 205; i++ {
			exWrite(t, dir, exID(i), exModelTurn(t, "m-"+fmt.Sprint(i), fmt.Sprintf("task %d", i)))
		}
		res, err := ListSessions(root, ws, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Rows) != 20 || res.Older != 185 || res.Skipped != 0 || res.NoTurnHidden != 0 {
			t.Fatalf("default: %d rows, %d older, %d skipped, %d hidden; want 20, 185, 0, 0", len(res.Rows), res.Older, res.Skipped, res.NoTurnHidden)
		}
		for i, r := range res.Rows {
			if r.ID != exID(205-i) {
				t.Fatalf("row %d is %s, want %s (newest first)", i, r.ID, exID(205-i))
			}
		}
		first := res.Rows[0]
		if first.Started != "2026-12-31 10:03:25" || !first.Scanned || first.Turns != 1 || first.Status != "success" || first.Model != "m-205" || first.Task != "task 205" {
			t.Errorf("first row = %+v", first)
		}
		all, err := ListSessions(root, ws, ListOptions{All: true})
		if err != nil || len(all.Rows) != 200 || all.Older != 5 {
			t.Errorf("--all: %d rows, %d older, %v; want 200 and 5", len(all.Rows), all.Older, err)
		}

		// Control: reversing the rows changes the table.
		var asIs, reversed bytes.Buffer
		if err := WriteSessionList(&asIs, res); err != nil {
			t.Fatal(err)
		}
		rev := res
		rev.Rows = slices.Clone(res.Rows)
		slices.Reverse(rev.Rows)
		if err := WriteSessionList(&reversed, rev); err != nil {
			t.Fatal(err)
		}
		if asIs.String() == reversed.String() {
			t.Errorf("control: the table with the sort reversed is the same")
		}
		out := asIs.String()
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if !strings.HasPrefix(lines[0], "ID ") || !strings.Contains(lines[0], "STARTED (UTC)") || !strings.Contains(lines[0], "TURNS") ||
			!strings.Contains(lines[0], "STATUS") || !strings.Contains(lines[0], "MODEL") || !strings.HasSuffix(lines[0], "TASK") {
			t.Errorf("header = %q, want the six columns", lines[0])
		}
		if lines[len(lines)-2] != "185 older sessions not shown" || lines[len(lines)-1] != "A listed session may still be open; export checks that." {
			t.Errorf("last lines = %q, want the older-sessions line then the may-still-be-open line", lines[len(lines)-2:])
		}
	})

	t.Run("each status", func(t *testing.T) {
		root, ws, dir := exSessionFolder(t)
		turn := func(status string) string {
			return exRec(t, "turn.started", "turn", 1) + exRec(t, "user.message", "content", "p") + exRec(t, "turn.completed", "status", status)
		}
		big := exRec(t, "turn.started", "turn", 1) + exRec(t, "user.message", "content", strings.Repeat("x", 5000)) + exRec(t, "turn.completed", "status", "success")
		files := map[int]string{
			1: turn("success"),
			2: turn("cancelled"),
			3: turn("error"),
			4: exRec(t, "turn.started", "turn", 1) + exRec(t, "user.message", "content", "p"),
			5: turn("success") + `{"v":1,"type":"user.mess`,
			6: turn("success") + "not json\n" + turn("success"),
			7: big,
			8: turn("weird"),
			9: exRec(t, "user.message", "content", "no turn.started"),
		}
		for n, c := range files {
			exWrite(t, dir, exID(n), c)
		}
		orig := maxListFileBytes
		t.Cleanup(func() { maxListFileBytes = orig })
		maxListFileBytes = 2000

		res, err := ListSessions(root, ws, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int]string{1: "success", 2: "cancelled", 3: "error", 4: "incomplete", 5: "torn", 6: "unreadable", 7: "not scanned", 8: "unrecognised", 9: "-"}
		if len(res.Rows) != len(want) {
			t.Fatalf("%d rows, want %d: %+v", len(res.Rows), len(want), res.Rows)
		}
		for _, r := range res.Rows {
			var n int
			for k := range want {
				if exID(k) == r.ID {
					n = k
				}
			}
			if r.Status != want[n] {
				t.Errorf("session %d: status %q, want %q", n, r.Status, want[n])
			}
			scanned := n != 6 && n != 7
			if r.Scanned != scanned {
				t.Errorf("session %d: Scanned = %v, want %v", n, r.Scanned, scanned)
			}
			if !scanned && (r.Turns != 0 || r.Task != "" || r.Model != "") {
				t.Errorf("session %d: an unscanned row holds scan columns: %+v", n, r)
			}
		}
		var out bytes.Buffer
		if err := WriteSessionList(&out, res); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "not scanned") {
			t.Errorf("the report does not show the not-scanned file:\n%s", out.String())
		}
	})

	t.Run("skipped entries and hidden files", func(t *testing.T) {
		root, ws, dir := exSessionFolder(t)
		exWrite(t, dir, exID(1), exModelTurn(t, "m", "p"))
		if err := os.MkdirAll(filepath.Join(dir, exID(1)+".checkpoints", "1"), 0o700); err != nil {
			t.Fatal(err)
		}
		// A file inside a .checkpoints folder is never opened; give it a name that
		// would be listed if the folder were read.
		exWrite(t, filepath.Join(dir, exID(1)+".checkpoints"), exID(9), exModelTurn(t, "NESTED", "NESTED"))
		for name, content := range map[string]string{".lock": "", "notes.txt": "hello", "index.json": "{}"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(filepath.Join(dir, exID(1)+sessionFileExt), filepath.Join(dir, exID(2)+sessionFileExt)); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
		if err := os.Mkdir(filepath.Join(dir, exID(3)+sessionFileExt), 0o700); err != nil {
			t.Fatal(err)
		}
		// Files with no turn are hidden and counted; choices and a torn tail are not hidden.
		exWrite(t, dir, exID(4), exRec(t, "model_changed", "endpoint", "e", "model", "m"))
		exWrite(t, dir, exID(5), "")
		exWrite(t, dir, exID(6), exRec(t, "model_changed", "endpoint", "e", "model", "m")+`{"v":1,"type":"user.mess`)

		res, err := ListSessions(root, ws, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		// Skipped: the .checkpoints folder, .lock, notes.txt, index.json, the
		// symlink and the directory with an id's name.
		if res.Skipped != 6 || res.NoTurnHidden != 2 || len(res.Rows) != 2 {
			t.Fatalf("skipped %d, hidden %d, rows %d; want 6, 2, 2: %+v", res.Skipped, res.NoTurnHidden, len(res.Rows), res.Rows)
		}
		if res.Rows[0].ID != exID(6) || res.Rows[0].Status != StatusTorn || res.Rows[1].ID != exID(1) {
			t.Errorf("rows = %+v, want the torn choices file then the session", res.Rows)
		}
		var out bytes.Buffer
		if err := WriteSessionList(&out, res); err != nil {
			t.Fatal(err)
		}
		s := out.String()
		if !strings.Contains(s, "2 sessions with no turn hidden\n") || !strings.Contains(s, "6 other entries skipped\n") ||
			strings.Contains(s, "NESTED") || strings.Index(s, "no turn hidden") > strings.Index(s, "other entries skipped") {
			t.Errorf("report:\n%s", s)
		}
	})

	t.Run("a hostile first message is cleaned and redacted before it is cut", func(t *testing.T) {
		root, ws, dir := exSessionFolder(t)
		secret := "sk-" + "ant-" + strings.Repeat("a", 30)
		long := strings.Repeat("é", 70)
		prompts := map[int]string{
			1: "\x1b[31mred\x1b[0m\x00\u202e evil\nsecond line with " + secret,
			2: strings.Repeat("x", 50) + " " + secret + " tail",
			3: long,
			4: "\n\nstarts with blank lines",
			5: "tab\tseparated\r\ncrlf",
		}
		for n, p := range prompts {
			exWrite(t, dir, exID(n), exModelTurn(t, "m \x1b[1m"+secret, p))
		}
		res, err := ListSessions(root, ws, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		task := map[string]string{}
		for _, r := range res.Rows {
			task[r.ID] = r.Task
			for _, cell := range []string{r.Task, r.Model} {
				if strings.ContainsAny(cell, "\x1b\x00\t\n\r\u202e") || strings.Contains(cell, "aaaaaaaa") {
					t.Errorf("%s: cell %q holds a control character or a secret", r.ID, cell)
				}
			}
		}
		if got := task[exID(1)]; !strings.HasPrefix(got, "red") || strings.Contains(got, "second line") {
			t.Errorf("task 1 = %q, want the cleaned first line only", got)
		}
		// The secret begins before the 60-rune cut and ends after it: cut first, a
		// fragment of it would be shown.
		if got := task[exID(2)]; strings.Contains(got, "sk-") || !strings.HasPrefix(got, strings.Repeat("x", 50)+" [redact") {
			t.Errorf("task 2 = %q, want the secret redacted whole before the cut, no fragment of it", got)
		}
		if got := task[exID(3)]; utf8.RuneCountInString(got) != listCellRunes+3 || !strings.HasSuffix(got, "...") || !utf8.ValidString(got) {
			t.Errorf("task 3 = %q (%d runes), want 60 runes and ...", got, utf8.RuneCountInString(got))
		}
		if got := task[exID(4)]; got != "" {
			t.Errorf("task 4 = %q, want the first line, which is empty", got)
		}
		if got := task[exID(5)]; got != "tab separated" {
			t.Errorf("task 5 = %q, want tab and CRLF handled", got)
		}
	})

	t.Run("the home and workspace roots are hidden in a row", func(t *testing.T) {
		root, ws, dir := exSessionFolder(t)
		exWrite(t, dir, exID(1), exModelTurn(t, "m", "edit /home/alice/proj/x.go and /work/proj/y.go"))
		res, err := ListSessions(root, ws, ListOptions{Home: "/home/alice", Workspaces: []string{"/work/proj"}})
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("list = %+v, %v", res, err)
		}
		if got := res.Rows[0].Task; got != "edit ~/proj/x.go and <workspace>/y.go" {
			t.Errorf("task = %q, want both roots hidden", got)
		}
	})

	// W3 of review 4b: the limit is counted in shown rows. Hidden files are opened
	// and counted but do not use up a place.
	t.Run("files with no turn do not use up the limit", func(t *testing.T) {
		root, ws, dir := exSessionFolder(t)
		for i := 1; i <= 25; i++ {
			exWrite(t, dir, exID(i), exModelTurn(t, "m", fmt.Sprintf("task %d", i)))
		}
		for i := 26; i <= 40; i++ { // the newest 15 hold no turn
			exWrite(t, dir, exID(i), exRec(t, "model_changed", "endpoint", "e", "model", "m"))
		}
		res, err := ListSessions(root, ws, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Rows) != listDefaultLimit || res.NoTurnHidden != 15 || res.Examined != 35 || res.Older != 5 || res.CapReached {
			t.Fatalf("rows %d, hidden %d, examined %d, older %d, cap reached %v; want 20, 15, 35, 5, false",
				len(res.Rows), res.NoTurnHidden, res.Examined, res.Older, res.CapReached)
		}
		if res.Rows[0].ID != exID(25) || res.Rows[19].ID != exID(6) {
			t.Errorf("rows run from %s to %s, want %s to %s", res.Rows[0].ID, res.Rows[19].ID, exID(25), exID(6))
		}
	})

	// W3 of review 4b: the cap on opens bounds the work, and a listing that shows
	// nothing because of it does not say that no session exists.
	t.Run("the cap on files opened", func(t *testing.T) {
		root, ws, dir := exSessionFolder(t)
		for i := 1; i <= 3; i++ { // older sessions with a turn, beyond the cap
			exWrite(t, dir, exID(i), exModelTurn(t, "m", "task"))
		}
		for i := 4; i <= 45; i++ { // the newest 42 hold no turn
			exWrite(t, dir, exID(i), exRec(t, "model_changed", "endpoint", "e", "model", "m"))
		}
		res, err := ListSessions(root, ws, ListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		maxOpened := listDefaultLimit * listExamineFactor
		if len(res.Rows) != 0 || res.Examined != maxOpened || res.NoTurnHidden != maxOpened || res.Older != 45-maxOpened || !res.CapReached {
			t.Fatalf("rows %d, examined %d, hidden %d, older %d, cap reached %v; want 0, %d, %d, %d, true",
				len(res.Rows), res.Examined, res.NoTurnHidden, res.Older, res.CapReached, maxOpened, maxOpened, 45-maxOpened)
		}
		var out bytes.Buffer
		if err := WriteSessionList(&out, res); err != nil {
			t.Fatal(err)
		}
		want := "No session with a turn was found in the newest 40 files examined.\n" +
			"5 older sessions not shown\n" +
			"list stopped after opening 40 files; older files were not opened\n" +
			"40 sessions with no turn hidden\n"
		if out.String() != want {
			t.Errorf("report:\n%s\nwant:\n%s", out.String(), want)
		}
		// Control: --all lifts the cap to 400, reaches the older sessions and shows them.
		all, err := ListSessions(root, ws, ListOptions{All: true})
		if err != nil || len(all.Rows) != 3 || all.CapReached || all.Older != 0 {
			t.Errorf("--all: %d rows, cap reached %v, older %d, %v; want 3 rows and no cap", len(all.Rows), all.CapReached, all.Older, err)
		}
	})

	t.Run("an empty or missing folder", func(t *testing.T) {
		root, ws, _ := exSessionFolder(t)
		for name, r := range map[string]string{"empty": root, "missing": filepath.Join(root, "nowhere")} {
			res, err := ListSessions(r, ws, ListOptions{})
			if err != nil || len(res.Rows) != 0 || res.Older != 0 || res.Skipped != 0 {
				t.Errorf("%s: %+v, %v; want an empty result and no error", name, res, err)
			}
			var out bytes.Buffer
			if err := WriteSessionList(&out, res); err != nil || out.String() != "No sessions recorded for this workspace.\n" {
				t.Errorf("%s: report %q, %v", name, out.String(), err)
			}
		}
		// Hidden files only: the message, then the count, and no may-still-be-open line.
		var out bytes.Buffer
		if err := WriteSessionList(&out, ListResult{NoTurnHidden: 3}); err != nil || out.String() != "No sessions recorded for this workspace.\n3 sessions with no turn hidden\n" {
			t.Errorf("report for hidden files only = %q, %v", out.String(), err)
		}
	})
}
