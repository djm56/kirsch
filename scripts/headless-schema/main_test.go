package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/jsonfe"
)

// regen asks TestRegenerate to rewrite the region of doc/headless.md. Setting
// KIRSCH_REGEN does the same; an agent that cannot set an environment variable on
// a command line passes this flag. CI sets neither, so CI only compares.
var regen = flag.Bool("regen", false, "rewrite the generated region of doc/headless.md (TestRegenerate)")

// testRoot returns the module root, found from the test's working folder.
func testRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root, err := moduleRoot(wd)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// readPage returns the text of doc/headless.md under root.
func readPage(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(pageRel))) // #nosec G304 -- the documentation page, named by the module root and a constant
	if err != nil {
		t.Fatalf("read %s: %v", pageRel, err)
	}
	return string(b)
}

// realRegion returns the generated region of the real page.
func realRegion(t *testing.T) string {
	t.Helper()
	region, err := extractRegion(readPage(t, testRoot(t)))
	if err != nil {
		t.Fatalf("%s: %v", pageRel, err)
	}
	return region
}

// realRender returns what render gives for the real Types and the real doc
// comments.
func realRender(t *testing.T) string {
	t.Helper()
	want, err := generate(testRoot(t))
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return want
}

// regionDiff returns "" when got equals want. Otherwise it returns a message that
// names the first differing line, the event type it belongs to and the command
// that regenerates the page. It never writes anything.
func regionDiff(got, want string) string {
	if got == want {
		return ""
	}
	gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
	n := 0
	for n < len(gl) && n < len(wl) && gl[n] == wl[n] {
		n++
	}
	typ := "(before the first type)"
	for i := min(n, len(wl)-1); i >= 0; i-- {
		if strings.HasPrefix(wl[i], "### ") {
			typ = strings.TrimPrefix(wl[i], "### ")
			break
		}
	}
	var g, w string
	if n < len(gl) {
		g = gl[n]
	}
	if n < len(wl) {
		w = wl[n]
	}
	return fmt.Sprintf("%s: the generated region differs from the event types at region line %d, in %s\n  page:      %q\n  generated: %q\nRegenerate with: go generate ./scripts/headless-schema",
		pageRel, n+1, typ, g, w)
}

// TestHeadlessSchemaIsCurrent pins the page to the types: the region of
// doc/headless.md equals what render gives. It catches a hand edit of the region
// and any change to a type, a tag, a doc comment or Types that was not
// regenerated. It never writes.
func TestHeadlessSchemaIsCurrent(t *testing.T) {
	want := realRender(t)
	got := realRegion(t)
	if msg := regionDiff(got, want); msg != "" {
		t.Fatal(msg)
	}

	// Control: one cell changed in memory must differ, and the message must say
	// which type and which command.
	changed := strings.Replace(got, "| always |", "| sometimes |", 1)
	if changed == got {
		t.Fatal("control: the region has no \"| always |\" cell to change")
	}
	msg := regionDiff(changed, want)
	if msg == "" {
		t.Fatal("control: a changed cell was not reported")
	}
	for _, need := range []string{jsonfe.Types[0].Type, "go generate ./scripts/headless-schema"} {
		if !strings.Contains(msg, need) {
			t.Errorf("control: the message lacks %q:\n%s", need, msg)
		}
	}
}

// TestRegionMarkers pins the marker rules: extractRegion and spliceRegion refuse a
// page with no BEGIN, no END, a marker twice, END before BEGIN or a marker inside
// a code fence, and splicing twice changes nothing more than once.
func TestRegionMarkers(t *testing.T) {
	good := "# Title\n\ntext\n\n" + beginMarker + "\nold\n" + endMarker + "\nafter\n"

	t.Run("a well-formed page splices", func(t *testing.T) {
		got, err := extractRegion(good)
		if err != nil || got != "old\n" {
			t.Fatalf("extractRegion = %q, %v; want %q", got, err, "old\n")
		}
		once, err := spliceRegion(good, "new\nlines\n")
		if err != nil {
			t.Fatal(err)
		}
		if want := "# Title\n\ntext\n\n" + beginMarker + "\nnew\nlines\n" + endMarker + "\nafter\n"; once != want {
			t.Fatalf("spliceRegion = %q; want %q", once, want)
		}
		twice, err := spliceRegion(once, "new\nlines\n")
		if err != nil || twice != once {
			t.Fatalf("a second splice changed the page: %q, %v", twice, err)
		}
		same, err := spliceRegion(good, got)
		if err != nil || same != good {
			t.Fatalf("splicing the page's own region changed it: %q, %v", same, err)
		}
		empty := beginMarker + "\n" + endMarker + "\n"
		if r, err := extractRegion(empty); err != nil || r != "" {
			t.Fatalf("adjacent markers: extractRegion = %q, %v", r, err)
		}
		if out, err := spliceRegion(empty, "x\n"); err != nil || out != beginMarker+"\nx\n"+endMarker+"\n" {
			t.Fatalf("adjacent markers: spliceRegion = %q, %v", out, err)
		}
		// A fence that closed before the markers does not hide them.
		fenced := "```\ntext\n```\n" + good
		if _, err := extractRegion(fenced); err != nil {
			t.Fatalf("a closed fence before the markers: %v", err)
		}
	})

	refused := []struct{ name, page string }{
		{"no BEGIN", "text\n" + endMarker + "\n"},
		{"no END", "text\n" + beginMarker + "\nold\n"},
		{"BEGIN twice", beginMarker + "\n" + beginMarker + "\n" + endMarker + "\n"},
		{"END twice", beginMarker + "\n" + endMarker + "\n" + endMarker + "\n"},
		{"END before BEGIN", endMarker + "\nold\n" + beginMarker + "\n"},
		{"BEGIN inside a fence", "```\n" + beginMarker + "\n```\n" + endMarker + "\n"},
		{"END inside a fence", beginMarker + "\n```\n" + endMarker + "\n```\n"},
		{"a marker that is not the whole line", "x " + beginMarker + "\n" + endMarker + "\n"},
		{"no markers at all", "# Title\n"},
	}
	for _, tc := range refused {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			if _, err := extractRegion(tc.page); err == nil {
				t.Error("extractRegion accepted the page")
			}
			if _, err := spliceRegion(tc.page, "new\n"); err == nil {
				t.Error("spliceRegion accepted the page")
			}
		})
	}

	t.Run("writeRegion keeps the mode and the bytes outside", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "page.md")
		if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeRegion(path, "new\n"); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path) // #nosec G304 -- a file in the test's own temp dir
		if err != nil {
			t.Fatal(err)
		}
		if want := "# Title\n\ntext\n\n" + beginMarker + "\nnew\n" + endMarker + "\nafter\n"; string(b) != want {
			t.Fatalf("page = %q; want %q", b, want)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v; want 0600", info.Mode().Perm(), err)
		}
		// A page with no markers is refused and left as it was.
		bad := filepath.Join(t.TempDir(), "bad.md")
		if err := os.WriteFile(bad, []byte("no markers\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := writeRegion(bad, "new\n"); err == nil {
			t.Fatal("writeRegion accepted a page with no markers")
		}
		if b, _ := os.ReadFile(bad); string(b) != "no markers\n" { // #nosec G304 -- a file in the test's own temp dir
			t.Fatalf("a refused page was changed: %q", b)
		}
	})

	// entries lists the names in dir, to show that no temporary file is left.
	entries := func(t *testing.T, dir string) []string {
		t.Helper()
		des, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, de := range des {
			names = append(names, de.Name())
		}
		return names
	}

	t.Run("writeRegion keeps a mode that is not the temporary file's", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "page.md")
		if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		// os.WriteFile applies the umask to a new file; set the mode under test.
		if err := os.Chmod(path, 0o644); err != nil { // #nosec G302 -- a test page in the test's own temp dir
			t.Fatal(err)
		}
		if err := writeRegion(path, "new\n"); err != nil {
			t.Fatal(err)
		}
		// os.CreateTemp makes a 0600 file; the page must come out 0644 after the rename.
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
			t.Fatalf("mode = %v, %v; want 0644", info.Mode().Perm(), err)
		}
		if got := entries(t, dir); len(got) != 1 || got[0] != "page.md" {
			t.Fatalf("folder holds %q; want only page.md", got)
		}
	})

	t.Run("writeRegion leaves the page unchanged when the write fails", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("a read-only folder does not stop this user from creating a file")
		}
		dir := t.TempDir()
		path := filepath.Join(dir, "page.md")
		if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		// With the folder read-only the temporary file cannot be created, so the
		// write fails before the rename.
		if err := os.Chmod(dir, 0o500); err != nil { // #nosec G302 -- the test's own temp dir
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // #nosec G302 -- lets TempDir remove it
		if err := writeRegion(path, "new\n"); err == nil {
			t.Fatal("writeRegion reported success in a read-only folder")
		}
		if b, _ := os.ReadFile(path); string(b) != good { // #nosec G304 -- a file in the test's own temp dir
			t.Fatalf("the page changed after a failed write: %q", b)
		}
		if got := entries(t, dir); len(got) != 1 || got[0] != "page.md" {
			t.Fatalf("folder holds %q; want only page.md", got)
		}
	})

	t.Run("writeRegion refuses a symlinked page", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "real.md")
		if err := os.WriteFile(target, []byte(good), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.md")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
		if err := writeRegion(link, "new\n"); err == nil {
			t.Fatal("writeRegion accepted a symlink")
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the symlink was replaced: %v, %v", fi, err)
		}
		if b, _ := os.ReadFile(target); string(b) != good { // #nosec G304 -- a file in the test's own temp dir
			t.Fatalf("the target changed: %q", b)
		}
	})
}

// headingsOf returns every "### " line of text, in order.
func headingsOf(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "### ") {
			out = append(out, l)
		}
	}
	return out
}

// wantHeadings returns the heading render writes for each entry: the type name
// and the Go type.
func wantHeadings(types []jsonfe.TypeEntry) []string {
	out := make([]string, len(types))
	for i, e := range types {
		out[i] = fmt.Sprintf("### `%s` (`%s`)", e.Type, reflect.TypeOf(e.Event))
	}
	return out
}

// sectionOf returns the lines of the type's section of region, from its heading
// to the next heading.
func sectionOf(t *testing.T, region, typ string) string {
	t.Helper()
	var out []string
	in := false
	for _, l := range strings.Split(region, "\n") {
		if strings.HasPrefix(l, "### ") {
			in = strings.HasPrefix(l, "### `"+typ+"` ")
		}
		if in {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no section for %q", typ)
	}
	return strings.Join(out, "\n")
}

// TestRenderListsEveryType pins the shape render gives: one heading per Types
// entry, in order, with its Go type; a type with no fields says so; an omitted
// field is named and has no row.
func TestRenderListsEveryType(t *testing.T) {
	got := realRender(t)
	want := wantHeadings(jsonfe.Types)
	if h := headingsOf(got); !slices.Equal(h, want) {
		t.Fatalf("headings = %q\nwant       %q", h, want)
	}

	for _, e := range jsonfe.Types {
		sec := sectionOf(t, got, e.Type)
		rt := reflect.TypeOf(e.Event)
		if rt.NumField()-len(e.Omit) == 0 {
			if !strings.Contains(sec, "No fields; data is {}") {
				t.Errorf("%s has no fields and its section does not say so:\n%s", e.Type, sec)
			}
		} else if strings.Contains(sec, "No fields") {
			t.Errorf("%s has fields and its section says it has none:\n%s", e.Type, sec)
		}
		for _, name := range e.Omit {
			f, _ := rt.FieldByName(name)
			jsonName, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if strings.Contains(sec, "| `"+jsonName+"` |") {
				t.Errorf("%s: the omitted field %s has a row", e.Type, jsonName)
			}
			if !strings.Contains(sec, "Not written: `"+jsonName+"`") {
				t.Errorf("%s: the section does not say %s is not written", e.Type, jsonName)
			}
		}
	}
	if sec := sectionOf(t, got, "context_added"); !strings.Contains(sec, "Not written: `lines`") {
		t.Errorf("context_added does not say \"Not written: `lines`\":\n%s", sec)
	}
	if sec := sectionOf(t, got, "turn_complete"); !strings.Contains(sec, "No fields; data is {}") {
		t.Errorf("turn_complete does not say it has no fields:\n%s", sec)
	}

	// Control: a Types slice with an entry dropped gives a different list.
	docs, err := readEventDocs(filepath.Join(testRoot(t), filepath.FromSlash(eventRel)))
	if err != nil {
		t.Fatal(err)
	}
	dropped, err := render(slices.Delete(slices.Clone(jsonfe.Types), 3, 4), docs)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Equal(headingsOf(dropped), want) {
		t.Error("control: dropping an entry did not change the headings")
	}
}

// wireField is one key of a line's data, as the real frontend wrote it.
type wireField struct {
	name    string // the key, dotted for a member of a nested object
	kind    string // the JSON kind: string, number, boolean, array, object or null
	present string // "always" or "sometimes"
}

// jsonKind names the JSON kind of a raw value by its first byte.
func jsonKind(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "empty"
	}
	switch s[0] {
	case '"':
		return "string"
	case 't', 'f':
		return "boolean"
	case '[':
		return "array"
	case '{':
		return "object"
	case 'n':
		return "null"
	default:
		return "number"
	}
}

// flatten adds every key of the JSON object raw to out with its kind, and the
// members of each nested object under a dotted name.
func flatten(prefix string, raw json.RawMessage, out map[string]string) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return err
	}
	for k, v := range obj {
		kind := jsonKind(v)
		out[prefix+k] = kind
		if kind == "object" {
			if err := flatten(prefix+k+".", v, out); err != nil {
				return err
			}
		}
	}
	return nil
}

// wireKeys sends ev through a real jsonfe.Frontend over a buffer, closes it and
// parses the one line it wrote. It checks the frame: exactly the keys type, seq
// and data, type equal to typ, seq 1. It returns the kind of every key of data,
// dotted for a nested object.
//
// A fresh Frontend per event is needed because nothing may follow session_ended.
// A zero approval_requested that no Decide answered makes Close return
// ErrLinesLost, which is expected and ignored for that one type.
func wireKeys(t *testing.T, typ string, ev any) map[string]string {
	t.Helper()
	var buf bytes.Buffer
	f := jsonfe.New(&buf)
	f.Send(ev)
	if err := f.Close(); err != nil && (typ != "approval_requested" || !errors.Is(err, jsonfe.ErrLinesLost)) {
		t.Fatalf("%s: close: %v", typ, err)
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 1 || lines[0] == "" {
		t.Fatalf("%s: wrote %d lines, want exactly one: %q", typ, len(lines), buf.String())
	}
	var frame map[string]json.RawMessage
	if err := json.Unmarshal([]byte(lines[0]), &frame); err != nil {
		t.Fatalf("%s: the line is not JSON: %v", typ, err)
	}
	keys := slices.Sorted(maps.Keys(frame))
	if !slices.Equal(keys, []string{"data", "seq", "type"}) {
		t.Fatalf("%s: the frame has keys %q, want data, seq, type", typ, keys)
	}
	if string(frame["type"]) != `"`+typ+`"` {
		t.Fatalf("%s: the frame's type is %s", typ, frame["type"])
	}
	if string(frame["seq"]) != "1" {
		t.Fatalf("%s: the frame's seq is %s, want 1", typ, frame["seq"])
	}
	out := map[string]string{}
	if err := flatten("", frame["data"], out); err != nil {
		t.Fatalf("%s: data is not an object: %v", typ, err)
	}
	return out
}

// wireOverrides are the events sent in place of a zero value: an empty tool_output
// chunk writes no line (jsonfe.go), so it is sent with an ID and a chunk.
var wireOverrides = map[string]any{
	"tool_output": event.CommandOutputChunk{ID: 1, Chunk: "x"},
}

// wireVariants are second events, sent to learn the members of an object that a
// zero value leaves out: session_started omits worktree when it is nil.
var wireVariants = map[string]any{
	"session_started": event.SessionStarted{Worktree: &event.WorktreeInfo{}},
}

// wireSchema returns, for each Types entry, the keys its line really carries,
// sorted by name. A top-level key that the zero value omits but the variant
// carries is "sometimes"; every other key is "always".
func wireSchema(t *testing.T) (order []string, wire map[string][]wireField) {
	t.Helper()
	wire = map[string][]wireField{}
	for _, e := range jsonfe.Types {
		order = append(order, e.Type)
		ev := e.Event
		if o, ok := wireOverrides[e.Type]; ok {
			ev = o
		}
		zero := wireKeys(t, e.Type, ev)
		all := maps.Clone(zero)
		present := map[string]string{}
		for k := range zero {
			present[k] = "always"
		}
		if v, ok := wireVariants[e.Type]; ok {
			for k, kind := range wireKeys(t, e.Type, v) {
				if _, in := all[k]; in {
					continue
				}
				all[k] = kind
				if strings.Contains(k, ".") {
					present[k] = "always"
				} else {
					present[k] = "sometimes"
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(all)) {
			wire[e.Type] = append(wire[e.Type], wireField{name: k, kind: all[k], present: present[k]})
		}
	}
	return order, wire
}

// schemaRow is one field row the page holds, under the heading of typ.
type schemaRow struct {
	typ, name, kind, present string
}

// pageSchema is what parseSchema read from a region: the type names of its
// headings, its rows, and what it could not read.
type pageSchema struct {
	headings []string
	rows     []schemaRow
	problems []string
}

// headingName returns the type name of a "### " heading: the text in its first
// pair of backticks, or the whole text when it has none.
func headingName(text string) string {
	if _, rest, ok := strings.Cut(text, "`"); ok {
		if name, _, ok := strings.Cut(rest, "`"); ok && name != "" {
			return name
		}
	}
	return text
}

// parseSchema reads the headings and field rows of a region. The region is the
// text between the markers and nothing else: the page's hand-written headings
// and tables are never passed to it. A row it cannot read is a problem, never
// skipped.
func parseSchema(region string) pageSchema {
	var ps pageSchema
	cur := ""
	for i, l := range strings.Split(region, "\n") {
		switch {
		case strings.HasPrefix(l, "### "):
			cur = headingName(strings.TrimPrefix(l, "### "))
			ps.headings = append(ps.headings, cur)
		case strings.HasPrefix(l, "| `"):
			cells := strings.Split(l, "|")
			if len(cells) != 7 || cells[0] != "" || cells[6] != "" {
				ps.problems = append(ps.problems, fmt.Sprintf("region line %d: a row must have five cells and no \"|\" inside one", i+1))
				continue
			}
			name := strings.TrimSpace(cells[1])
			if len(name) < 3 || !strings.HasSuffix(name, "`") {
				ps.problems = append(ps.problems, fmt.Sprintf("region line %d: the first cell %q is not one backticked name", i+1, name))
				continue
			}
			if cur == "" {
				ps.problems = append(ps.problems, fmt.Sprintf("region line %d: a row before any type heading", i+1))
				continue
			}
			ps.rows = append(ps.rows, schemaRow{
				typ:     cur,
				name:    name[1 : len(name)-1],
				kind:    strings.TrimSpace(cells[3]),
				present: strings.TrimSpace(cells[4]),
			})
		}
	}
	return ps
}

// kindsAgree reports whether the page's type word fits the JSON kind the wire
// carried. A zero float and a zero int both encode as 0, so "number" fits both
// "integer" and "number".
func kindsAgree(word, kind string) bool {
	switch word {
	case "integer", "number":
		return kind == "number"
	case "string":
		return kind == "string"
	case "boolean":
		return kind == "boolean"
	case "array of strings":
		return kind == "array"
	case "object":
		return kind == "object"
	default:
		return false
	}
}

// compareSchema compares the page's headings and rows with the types the wire
// writes, in both directions, and returns one message per difference: a type with
// no heading, a heading with no Types entry, a row twice, a wire key with no row,
// a row with no wire key, a type word that differs and a presence word that
// differs. An empty result means they agree. It is pure.
func compareSchema(types []string, wire map[string][]wireField, ps pageSchema) []string {
	msgs := slices.Clone(ps.problems)
	known := map[string]bool{}
	for _, ty := range types {
		known[ty] = true
	}
	heads := map[string]int{}
	for _, h := range ps.headings {
		heads[h]++
	}
	for _, ty := range types {
		switch heads[ty] {
		case 0:
			msgs = append(msgs, fmt.Sprintf("type %s: the page has no heading", ty))
		case 1:
		default:
			msgs = append(msgs, fmt.Sprintf("type %s: the heading appears twice", ty))
		}
	}
	reported := map[string]bool{}
	for _, h := range ps.headings {
		if !known[h] && !reported[h] {
			reported[h] = true
			msgs = append(msgs, fmt.Sprintf("heading %q has no Types entry", h))
		}
	}

	byType := map[string]map[string]schemaRow{}
	for _, r := range ps.rows {
		if !known[r.typ] {
			continue // its heading is reported above; its rows would only repeat that
		}
		if byType[r.typ] == nil {
			byType[r.typ] = map[string]schemaRow{}
		}
		if _, dup := byType[r.typ][r.name]; dup {
			msgs = append(msgs, fmt.Sprintf("%s: the row %q appears twice", r.typ, r.name))
			continue
		}
		byType[r.typ][r.name] = r
	}
	for _, ty := range types {
		onWire := map[string]bool{}
		for _, w := range wire[ty] {
			onWire[w.name] = true
			r, ok := byType[ty][w.name]
			if !ok {
				msgs = append(msgs, fmt.Sprintf("%s: the wire carries %q and the page has no row for it", ty, w.name))
				continue
			}
			if !kindsAgree(r.kind, w.kind) {
				msgs = append(msgs, fmt.Sprintf("%s: row %q: the page says type %q, the wire carries %s", ty, w.name, r.kind, w.kind))
			}
			if r.present != w.present {
				msgs = append(msgs, fmt.Sprintf("%s: row %q: the page says present %q, the wire has it %q", ty, w.name, r.present, w.present))
			}
		}
		for _, name := range slices.Sorted(maps.Keys(byType[ty])) {
			if !onWire[name] {
				msgs = append(msgs, fmt.Sprintf("%s: the page has a row for %q that the wire does not carry", ty, name))
			}
		}
	}
	return msgs
}

// floorProblem returns a message when the parser read fewer rows than the wire
// has keys. It is a floor, so a parser that finds nothing cannot pass.
func floorProblem(ps pageSchema, wire map[string][]wireField) string {
	n := 0
	for _, ws := range wire {
		n += len(ws)
	}
	if n == 0 {
		return "the wire has no keys at all"
	}
	if len(ps.rows) < n {
		return fmt.Sprintf("the parser read %d rows and the wire has %d keys", len(ps.rows), n)
	}
	return ""
}

// TestSchemaMatchesTheWire is the independent oracle: the page's rows, read back
// from the region alone, must be the keys the real frontend writes for each
// event, with the same kind and presence, in both directions. Its controls are in
// TestSchemaChecker.
func TestSchemaMatchesTheWire(t *testing.T) {
	order, wire := wireSchema(t)
	ps := parseSchema(realRegion(t))
	// The comparison first, so a failure names the key; the floor after it.
	if msgs := compareSchema(order, wire, ps); len(msgs) > 0 {
		t.Fatalf("the page and the wire disagree:\n  %s", strings.Join(msgs, "\n  "))
	}
	if msg := floorProblem(ps, wire); msg != "" {
		t.Fatal(msg)
	}
}

// editRow finds the row whose first cell is `name` in the section of typ and
// replaces that line with fn(line). It fails the test when there is no such row.
func editRow(t *testing.T, region, typ, name string, fn func(line string) []string) string {
	t.Helper()
	lines := strings.Split(region, "\n")
	in := false
	for i, l := range lines {
		if strings.HasPrefix(l, "### ") {
			in = strings.HasPrefix(l, "### `"+typ+"` ")
		}
		if in && strings.HasPrefix(l, "| `"+name+"` |") {
			out := append(slices.Clone(lines[:i]), fn(l)...)
			return strings.Join(append(out, lines[i+1:]...), "\n")
		}
	}
	t.Fatalf("no row %q in the section of %q", name, typ)
	return ""
}

// mustRefuse fails the test unless render returns an error containing want and no
// text.
func mustRefuse(t *testing.T, types []jsonfe.TypeEntry, docs eventDocs, want string) {
	t.Helper()
	text, err := render(types, docs)
	if err == nil {
		t.Fatalf("render accepted the input; want an error containing %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("render error = %q; want it to contain %q", err, want)
	}
	if text != "" {
		t.Fatalf("render returned a partial page with its error: %q", text)
	}
}

// TestSchemaChecker is the permanent control of the wire check: in memory, on
// every run, each difference the comparison is meant to find is put into the real
// region and must be found, once, and the unmodified region must agree.
func TestSchemaChecker(t *testing.T) {
	order, wire := wireSchema(t)
	region := realRegion(t)

	if msgs := compareSchema(order, wire, parseSchema(region)); len(msgs) != 0 {
		t.Fatalf("the unmodified region does not agree: %q", msgs)
	}

	// session_started.session_id is a string row that is always present.
	const typ, name = "session_started", "session_id"
	cases := []struct {
		name   string
		region string
		want   string
	}{
		{"a row removed", editRow(t, region, typ, name, func(string) []string { return nil }), "the page has no row for it"},
		{"a row added", editRow(t, region, typ, name, func(l string) []string {
			return []string{l, "| `bogus` | `Bogus` | string | always |  |"}
		}), "that the wire does not carry"},
		{"a type word changed", editRow(t, region, typ, name, func(l string) []string {
			return []string{strings.Replace(l, "| string |", "| boolean |", 1)}
		}), "the page says type"},
		{"a presence word changed", editRow(t, region, typ, name, func(l string) []string {
			return []string{strings.Replace(l, "| always |", "| sometimes |", 1)}
		}), "the page says present"},
		{"a row twice", editRow(t, region, typ, name, func(l string) []string { return []string{l, l} }), "appears twice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.region == region {
				t.Fatal("the control did not change the region")
			}
			msgs := compareSchema(order, wire, parseSchema(tc.region))
			if len(msgs) != 1 || !strings.Contains(msgs[0], tc.want) {
				t.Fatalf("messages = %q; want exactly one containing %q", msgs, tc.want)
			}
		})
	}

	t.Run("a heading cut", func(t *testing.T) {
		cut := strings.Replace(region, "### `nudge` (`event.Nudge`)\n", "", 1)
		if cut == region {
			t.Fatal("the control did not change the region")
		}
		msgs := compareSchema(order, wire, parseSchema(cut))
		if !slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, "type nudge: the page has no heading") }) {
			t.Fatalf("messages = %q; want one naming the missing heading of nudge", msgs)
		}
	})

	// The region limit holds and matters: a hand-written H3 with a table under it
	// after the END marker is never read, and the same lines inside the region are
	// a heading with no Types entry.
	t.Run("the region limit", func(t *testing.T) {
		hand := "### Flags\n\n| `--x` | `X` | string | always |  |\n"
		page := readPage(t, testRoot(t))
		outside := page + "\n" + hand
		got, err := extractRegion(outside)
		if err != nil || got != region {
			t.Fatalf("text after the END marker changed the region: %v", err)
		}
		if msgs := compareSchema(order, wire, parseSchema(got)); len(msgs) != 0 {
			t.Fatalf("a hand-written H3 after the END marker was read: %q", msgs)
		}
		inside := region + hand
		msgs := compareSchema(order, wire, parseSchema(inside))
		if len(msgs) != 1 || !strings.Contains(msgs[0], `heading "Flags" has no Types entry`) {
			t.Fatalf("the same lines inside the region: messages = %q", msgs)
		}
	})

	t.Run("the row floor", func(t *testing.T) {
		if floorProblem(parseSchema(region), wire) != "" {
			t.Fatal("the real region is under the floor")
		}
		if floorProblem(parseSchema(""), wire) == "" {
			t.Fatal("a parser that reads nothing passed the floor")
		}
		if len(compareSchema(order, wire, parseSchema(""))) == 0 {
			t.Fatal("an empty region agreed with the wire")
		}
	})

	t.Run("a row it cannot read is reported", func(t *testing.T) {
		bad := editRow(t, region, typ, name, func(l string) []string { return []string{l + " extra |"} })
		if msgs := compareSchema(order, wire, parseSchema(bad)); len(msgs) == 0 {
			t.Fatal("a row with too many cells was skipped")
		}
	})

	// Refusals the generator makes, so that a page is never written from input the
	// checker could not read back. The full list is TestRenderRefusals.
	t.Run("render refuses", func(t *testing.T) {
		mustRefuse(t, []jsonfe.TypeEntry{{Type: "m", Event: mapEvent{M: map[string]string{}}}},
			docsFor("mapEvent"), "unmapped kind")
		mustRefuse(t, []jsonfe.TypeEntry{{Type: "m", Event: plainEvent{A: 1}}},
			eventDocs{"plainEvent": {Doc: "plainEvent has a | in it.\n"}}, `holds a "|"`)
		mustRefuse(t, []jsonfe.TypeEntry{{Type: "m", Event: plainEvent{A: 1}}}, eventDocs{}, "no doc comment")
	})
}

// mapEvent, plainEvent, noNameEvent, dashEvent and noTagEvent are event types that
// the generator must refuse or list; they exist only for the tests below.
type (
	mapEvent struct {
		M map[string]string `json:"m"`
	}
	plainEvent struct {
		A int `json:"a"`
	}
	noNameEvent struct {
		A int `json:",omitempty"`
	}
	dashEvent struct {
		A int `json:"-"`
	}
	noTagEvent struct{ A int }
	// pipeTagEvent and ltTagEvent carry a tag name that encoding/json accepts and
	// that a table row cannot hold.
	pipeTagEvent struct {
		A int `json:"a|b"`
	}
	ltTagEvent struct {
		A int `json:"a<b"`
	}
	// pipeNestedEvent reaches the bad tag through a nested object.
	pipeNestedEvent struct {
		N pipeTagEvent `json:"n"`
	}
)

// docsFor returns doc comments for the named test types: one line each, and no
// field comments.
func docsFor(names ...string) eventDocs {
	d := eventDocs{}
	for _, n := range names {
		d[n] = typeDoc{Doc: n + " is a type for a test.\n", Fields: map[string]string{}}
	}
	return d
}

// TestRenderRefusals pins every way render fails: each is an error and no partial
// page.
func TestRenderRefusals(t *testing.T) {
	entry := func(ev any) []jsonfe.TypeEntry { return []jsonfe.TypeEntry{{Type: "x", Event: ev}} }
	t.Run("unmapped kind", func(t *testing.T) {
		mustRefuse(t, entry(mapEvent{M: map[string]string{}}), docsFor("mapEvent"), "unmapped kind")
	})
	t.Run("missing doc comment", func(t *testing.T) {
		mustRefuse(t, entry(plainEvent{A: 1}), eventDocs{}, "no doc comment")
		mustRefuse(t, entry(plainEvent{A: 1}), eventDocs{"plainEvent": {}}, "no doc comment")
	})
	t.Run("pipe in the type comment", func(t *testing.T) {
		mustRefuse(t, entry(plainEvent{A: 1}), eventDocs{"plainEvent": {Doc: "a | b\n"}}, `holds a "|"`)
	})
	t.Run("pipe in a field comment", func(t *testing.T) {
		d := docsFor("plainEvent")
		d["plainEvent"].Fields["A"] = "a | b\n"
		mustRefuse(t, entry(plainEvent{A: 1}), d, `holds a "|"`)
	})
	t.Run("pipe in a tag name", func(t *testing.T) {
		mustRefuse(t, entry(pipeTagEvent{A: 1}), docsFor("pipeTagEvent"), "pipeTagEvent.A")
		mustRefuse(t, entry(pipeTagEvent{A: 1}), docsFor("pipeTagEvent"), `the Field cell would hold a "|"`)
		mustRefuse(t, entry(pipeNestedEvent{}), docsFor("pipeNestedEvent", "pipeTagEvent"), "pipeTagEvent.A")
	})
	t.Run("less-than in a tag name", func(t *testing.T) {
		mustRefuse(t, entry(ltTagEvent{A: 1}), docsFor("ltTagEvent"), "ltTagEvent.A")
		mustRefuse(t, entry(ltTagEvent{A: 1}), docsFor("ltTagEvent"), `the Field cell would hold a "<"`)
	})
	t.Run("tag with no name", func(t *testing.T) {
		mustRefuse(t, entry(noNameEvent{A: 1}), docsFor("noNameEvent"), "no json name")
	})
	t.Run("tag is a dash", func(t *testing.T) {
		mustRefuse(t, entry(dashEvent{A: 1}), docsFor("dashEvent"), "no json name")
	})
	t.Run("no tag at all", func(t *testing.T) {
		mustRefuse(t, entry(noTagEvent{A: 1}), docsFor("noTagEvent"), "no json tag")
	})
	t.Run("event is not a struct", func(t *testing.T) {
		mustRefuse(t, entry(5), eventDocs{}, "not a struct")
	})
	t.Run("Omit names a field that is not there", func(t *testing.T) {
		es := []jsonfe.TypeEntry{{Type: "x", Event: plainEvent{A: 1}, Omit: []string{"Nope"}}}
		mustRefuse(t, es, docsFor("plainEvent"), "not a field")
	})
	t.Run("a good entry renders", func(t *testing.T) {
		text, err := render(entry(plainEvent{A: 1}), docsFor("plainEvent"))
		if err != nil || !strings.Contains(text, "| `a` | `A` | integer | always |  |") {
			t.Fatalf("render = %q, %v", text, err)
		}
	})
}

// rawSpecial returns the first character of s that Markdown or HTML would act on
// and that is not escaped the way escapeMarkdown writes it: a "<", ">", "`", "*",
// "_", "[" or "]" as it stands, a "&" that does not start one of the three
// entities, or a backslash that does not escape one of the six characters.
func rawSpecial(s string) (string, bool) {
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; r {
		case '\\':
			if i+1 < len(rs) && strings.ContainsRune("\\`*_[]", rs[i+1]) {
				i++ // the escaped character is the escape's own
				continue
			}
			return `\`, true
		case '<', '>', '`', '*', '_', '[', ']':
			return string(r), true
		case '&':
			rest := string(rs[i:])
			if strings.HasPrefix(rest, "&amp;") || strings.HasPrefix(rest, "&lt;") || strings.HasPrefix(rest, "&gt;") {
				continue
			}
			return "&", true
		}
	}
	return "", false
}

// regionLtProblems applies the rule for "<": line 1 of a region is the generator's
// own header comment and must equal it exactly; no later line holds a raw "<",
// because the generator writes no tag there, so any "<" came from a comment and
// must have been escaped.
func regionLtProblems(region string) []string {
	var out []string
	for i, l := range strings.Split(region, "\n") {
		switch {
		case i == 0:
			if l != headerLine {
				out = append(out, "line 1 is not the fixed header comment")
			}
		case strings.Contains(l, "<"):
			out = append(out, fmt.Sprintf("line %d holds a raw \"<\"", i+1))
		}
	}
	return out
}

// TestRenderEscapes pins escapeMarkdown through render: a description and a Notes
// cell holding HTML and Markdown come out escaped and none comes out raw, and the
// real region holds no raw "<" outside its header line.
func TestRenderEscapes(t *testing.T) {
	const raw = "escEvent has <branch>, *x*, _y_, [z](u), a `tick`, a back\\slash and R&D."
	type escEvent struct {
		Text string `json:"text"`
	}
	docs := eventDocs{"escEvent": {Doc: raw + "\n", Fields: map[string]string{"Text": raw + "\n"}}}
	text, err := render([]jsonfe.TypeEntry{{Type: "esc", Event: escEvent{Text: "x"}}}, docs)
	if err != nil {
		t.Fatal(err)
	}
	var desc, cell string
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(l, "> "):
			desc = strings.TrimPrefix(l, "> ")
		case strings.HasPrefix(l, "| `text` |"):
			cells := strings.Split(l, "|")
			cell = strings.TrimSpace(cells[5])
		}
	}
	for name, got := range map[string]string{"description": desc, "Notes cell": cell} {
		if got == "" {
			t.Fatalf("no %s in:\n%s", name, text)
		}
		if c, found := rawSpecial(got); found {
			t.Errorf("%s holds a raw %q: %s", name, c, got)
		}
		for _, need := range []string{"&lt;branch&gt;", `\*x\*`, `\_y\_`, `\[z\](u)`, "\\`tick\\`", `back\\slash`, "R&amp;D"} {
			if !strings.Contains(got, need) {
				t.Errorf("%s lacks %q: %s", name, need, got)
			}
		}
	}

	// Control: what the identity function would have written is found raw, one
	// form at a time, so the detector can fail.
	for _, form := range []string{"<branch>", "*x*", "_y_", "[z](u)", "`tick`", `back\slash`, "R&D"} {
		if _, found := rawSpecial(form); !found {
			t.Errorf("control: the raw form %q was not found", form)
		}
		if _, found := rawSpecial(escapeMarkdown(form)); found {
			t.Errorf("control: %q escaped is still found raw: %s", form, escapeMarkdown(form))
		}
	}

	// The real region: line 1 is the header, lines 2 onward hold no raw "<".
	region := realRegion(t)
	if p := regionLtProblems(region); len(p) != 0 {
		t.Errorf("the real region: %q", p)
	}
	lines := strings.Split(region, "\n")
	bad := slices.Clone(lines)
	bad[2] += " <b>"
	if p := regionLtProblems(strings.Join(bad, "\n")); len(p) != 1 || !strings.Contains(p[0], "line 3") {
		t.Errorf("control: a raw \"<\" on line 3 gave %q", p)
	}
	changed := slices.Clone(lines)
	changed[0] = strings.Replace(changed[0], "Generated", "Made", 1)
	if p := regionLtProblems(strings.Join(changed, "\n")); len(p) != 1 || !strings.Contains(p[0], "line 1") {
		t.Errorf("control: a changed header gave %q", p)
	}
	if p := regionLtProblems(headerLine + "\n"); len(p) != 0 {
		t.Errorf("control: the header alone was flagged: %q", p)
	}
}

// TestRegenerate rewrites the region of doc/headless.md from the types. It is the
// one test that writes, so it is skipped unless -regen is passed or KIRSCH_REGEN
// is set; CI sets neither. It changes only the region, keeps every byte outside
// the markers, and a second run changes nothing.
func TestRegenerate(t *testing.T) {
	if !*regen && os.Getenv("KIRSCH_REGEN") == "" {
		t.Skip("pass -regen (or set KIRSCH_REGEN) to rewrite the region of " + pageRel)
	}
	root := testRoot(t)
	path := filepath.Join(root, filepath.FromSlash(pageRel))
	region, err := generate(root)
	if err != nil {
		t.Fatal(err)
	}
	before := readPage(t, root)
	old, err := extractRegion(before)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeRegion(path, region); err != nil {
		t.Fatal(err)
	}
	after := readPage(t, root)
	if restored, err := spliceRegion(after, old); err != nil || restored != before {
		t.Fatalf("a byte outside the markers changed (%v)", err)
	}
	if got, err := extractRegion(after); err != nil || got != region {
		t.Fatalf("the region is not what render gave (%v)", err)
	}
	if err := writeRegion(path, region); err != nil {
		t.Fatal(err)
	}
	if again := readPage(t, root); again != after {
		t.Fatal("a second run changed the page")
	}
}
