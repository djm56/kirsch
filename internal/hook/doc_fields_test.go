package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// This file keeps doc/hooks.md true to the Go types (milestone 8.5, m85-d10).
//
// The page marks each field table with an exact heading and one table of rows
// "| Field | Type | Present | Meaning |" under it:
//
//	### Payload fields: common
//	### Payload fields: `session_start`    (and patch_applied, command_finished, session_end)
//	### Response fields: `session_start`
//
// A data row starts with "| `" and a backticked JSON name; a prose mention of a name
// is not a row, so a field cannot pass by being named in a paragraph. A nested
// object lists its members as further rows with a dotted name ("models.main").
//
// The tests compare the rows with the Go types in both directions, name by name,
// and also the type word and the presence word. A retyped or removed field is a
// version 2 payload (D4), so a test that ignored type and presence would let one
// through. The checker is a pure function (compareTable), so TestDocFieldChecker
// can break it in memory and prove that each direction fails.

// docPath is the hooks page, relative to the module root.
const docPath = "doc/hooks.md"

// The exact headings of the six field tables.
const (
	headingCommon   = "### Payload fields: common"
	headingResponse = "### Response fields: `session_start`"
	headingPayload  = "### Payload fields: "
	headingRespPfx  = "### Response fields: "
	stdoutSentence  = "stdout is read only for `session_start`"
)

// payloadHeading is the heading of one event's payload table.
func payloadHeading(event string) string { return headingPayload + "`" + event + "`" }

// eventPayloads maps each event name to the Go type of its payload. A new Event*
// constant with no entry here fails TestDocFieldsCoverEveryEvent.
var eventPayloads = map[string]reflect.Type{
	EventSessionStart:    reflect.TypeOf(SessionStart{}),
	EventPatchApplied:    reflect.TypeOf(PatchApplied{}),
	EventCommandFinished: reflect.TypeOf(CommandFinished{}),
	EventSessionEnd:      reflect.TypeOf(SessionEnd{}),
}

// sortedEvents returns the keys of eventPayloads in a fixed order.
func sortedEvents() []string {
	out := make([]string, 0, len(eventPayloads))
	for ev := range eventPayloads {
		out = append(out, ev)
	}
	sort.Strings(out)
	return out
}

// untrustedRows names the rows whose Meaning cell must say the text is untrusted:
// the model-written values a hook must not pass to a shell (R4).
var untrustedRows = map[string][]string{
	EventPatchApplied:    {"files", "diff"},
	EventCommandFinished: {"argv"},
}

// goRow is one field as the Go type describes it.
type goRow struct{ Name, Type, Present string }

// docRow is one data row of a table in the page.
type docRow struct {
	Name, Type, Present, Meaning string
	Line                         int
}

// ---- Go side ---------------------------------------------------------------------

// jsonField reads the json tag of f. skip is true for a field the encoder leaves
// out ("-" or unexported); an error is a tag the test cannot read honestly.
func jsonField(f reflect.StructField) (name string, omitEmpty, skip bool, err error) {
	tag, has := f.Tag.Lookup("json")
	if tag == "-" || (f.PkgPath != "" && !f.Anonymous) {
		return "", false, true, nil
	}
	if f.Anonymous {
		if has {
			return "", false, false, fmt.Errorf("embedded field %s has a json tag; the checker flattens only untagged ones", f.Name)
		}
		return "", false, true, nil // an embedded struct is flattened into its own table
	}
	parts := strings.Split(tag, ",")
	if parts[0] == "" {
		return "", false, false, fmt.Errorf("field %s has no json name; the encoder would use the Go name", f.Name)
	}
	for _, opt := range parts[1:] {
		if opt == "omitempty" {
			omitEmpty = true
		}
	}
	return parts[0], omitEmpty, false, nil
}

// checkEmbedded compares the embedded (anonymous) fields of t with want, by Go field
// name, and returns one message for each difference. jsonField skips an untagged
// embedded struct, on the belief that it is Common, whose fields have a table of their
// own. A second embedded struct, or an event type that stopped embedding Common, would
// then drop fields from the Go side and from the doc side alike, and the comparison
// would still agree. This check closes that gap: an event type embeds Common and
// nothing else, and Common embeds nothing.
func checkEmbedded(t reflect.Type, want []string) []string {
	var got []string
	for i := 0; i < t.NumField(); i++ {
		if f := t.Field(i); f.Anonymous {
			got = append(got, f.Name)
		}
	}
	has := func(list []string, name string) bool {
		for _, n := range list {
			if n == name {
				return true
			}
		}
		return false
	}
	var out []string
	for _, name := range got {
		if !has(want, name) {
			out = append(out, fmt.Sprintf("%s embeds %s, which the checker would flatten away unseen; only %v may be embedded", t.Name(), name, want))
		}
	}
	for _, name := range want {
		if !has(got, name) {
			out = append(out, fmt.Sprintf("%s does not embed %s; the checker reads the common fields from that embedded struct", t.Name(), name))
		}
	}
	return out
}

// payloadKind is the type word of a payload field. A kind it does not know is an
// error ("unmapped kind"), so a new kind cannot slip through unlabelled.
func payloadKind(t reflect.Type) (string, error) {
	switch {
	case t.Kind() == reflect.String:
		return "string", nil
	case t.Kind() == reflect.Bool:
		return "boolean", nil
	case t.Kind() == reflect.Int, t.Kind() == reflect.Int64:
		return "integer", nil
	case t.Kind() == reflect.Float64:
		return "number", nil
	case t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Float64:
		return "number", nil
	case t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.String:
		return "array of strings", nil
	case t.Kind() == reflect.Struct:
		return "object", nil
	}
	return "", fmt.Errorf("unmapped kind %s", t)
}

// payloadRows returns the rows of a payload struct: each tagged field in order,
// present "sometimes" with omitempty and "always" without, and for a struct-typed
// field its own row plus dotted rows for its members, recursively. An embedded
// untagged struct (Common) is skipped: its fields are the common table's.
func payloadRows(t reflect.Type, prefix string) ([]goRow, error) {
	var rows []goRow
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, omit, skip, err := jsonField(f)
		if err != nil {
			return nil, err
		}
		if skip {
			continue
		}
		kind, err := payloadKind(f.Type)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t.Name(), f.Name, err)
		}
		present := "always"
		if omit {
			present = "sometimes"
		}
		rows = append(rows, goRow{prefix + name, kind, present})
		if f.Type.Kind() == reflect.Struct {
			sub, err := payloadRows(f.Type, prefix+name+".")
			if err != nil {
				return nil, err
			}
			rows = append(rows, sub...)
		}
	}
	return rows, nil
}

// responseRows returns the rows of the wire type of a session_start response. The
// payload rule cannot be used: rawSessionStart has no omitempty and a *string, and a
// hook is never required to send any field (printing nothing is a success), so every
// field is "sometimes". The type word comes from a kind map of its own.
func responseRows(t reflect.Type) ([]goRow, error) {
	var rows []goRow
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, skip, err := jsonField(f)
		if err != nil {
			return nil, err
		}
		if skip {
			continue
		}
		var kind string
		switch {
		case f.Type.Kind() == reflect.Pointer && f.Type.Elem().Kind() == reflect.String:
			kind = "string"
		case f.Type.Kind() == reflect.Slice && f.Type.Elem().Kind() == reflect.String:
			kind = "array of strings"
		default:
			return nil, fmt.Errorf("%s.%s: unmapped response kind %s", t.Name(), f.Name, f.Type)
		}
		rows = append(rows, goRow{name, kind, "sometimes"})
	}
	return rows, nil
}

// ---- Doc side --------------------------------------------------------------------

// docLine is one line of the page that is outside a code fence.
type docLine struct {
	No   int
	Text string
}

// fencedBlock is one fenced code block.
type fencedBlock struct {
	Lang string
	Body string
	Line int // 1-based line of the opening fence
}

// docSection is a heading line and what follows it up to the next heading. A "#"
// inside a code fence (a shell comment, a TOML comment) is not a heading.
type docSection struct {
	Heading string // the heading line, trimmed; "" for the text before the first one
	Lines   []docLine
	Blocks  []fencedBlock
}

// scanDoc splits the page into sections, reading code fences so that their content
// is neither a heading nor a table row.
func scanDoc(text string) []docSection {
	secs := []docSection{{}}
	inFence := false
	var cur fencedBlock
	var body []string
	for i, l := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(l)
		cs := &secs[len(secs)-1]
		switch {
		case strings.HasPrefix(trimmed, "```"):
			if inFence {
				cur.Body = strings.Join(body, "\n")
				cs.Blocks = append(cs.Blocks, cur)
				inFence, body = false, nil
			} else {
				inFence = true
				cur = fencedBlock{Lang: strings.TrimSpace(strings.TrimPrefix(trimmed, "```")), Line: i + 1}
			}
		case inFence:
			body = append(body, l)
		case strings.HasPrefix(trimmed, "#"):
			secs = append(secs, docSection{Heading: trimmed})
		default:
			cs.Lines = append(cs.Lines, docLine{No: i + 1, Text: l})
		}
	}
	return secs
}

// findSection returns the section whose heading is exactly heading.
func findSection(secs []docSection, heading string) (docSection, bool) {
	for _, s := range secs {
		if s.Heading == heading {
			return s, true
		}
	}
	return docSection{}, false
}

// rows reads the data rows of the section: lines that start "| `". Each must have
// exactly four cells (Field, Type, Present, Meaning) and a backticked name. A row it
// cannot read is reported, never skipped.
func (s docSection) rows() ([]docRow, []string) {
	var out []docRow
	var problems []string
	for _, l := range s.Lines {
		trimmed := strings.TrimSpace(l.Text)
		if !strings.HasPrefix(trimmed, "| `") {
			continue
		}
		cells := strings.Split(trimmed, "|")
		if len(cells) != 6 || cells[0] != "" || cells[5] != "" {
			problems = append(problems, fmt.Sprintf("line %d: a row must have four cells and no \"|\" inside one", l.No))
			continue
		}
		name := strings.TrimSpace(cells[1])
		if len(name) < 3 || !strings.HasPrefix(name, "`") || !strings.HasSuffix(name, "`") || strings.Contains(name[1:len(name)-1], "`") {
			problems = append(problems, fmt.Sprintf("line %d: the first cell %q is not one backticked name", l.No, name))
			continue
		}
		out = append(out, docRow{
			Name:    name[1 : len(name)-1],
			Type:    strings.TrimSpace(cells[2]),
			Present: strings.TrimSpace(cells[3]),
			Meaning: strings.TrimSpace(cells[4]),
			Line:    l.No,
		})
	}
	return out, problems
}

// readDoc returns the page text.
func readDoc(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), filepath.FromSlash(docPath)))
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}
	return string(data)
}

// ---- The comparison --------------------------------------------------------------

// compareTable compares the rows of one doc table with the rows of its Go type and
// returns one message per difference, naming label and the field: a row with no Go
// field, a Go field with no row, a type word that differs, a presence word that
// differs, and a name documented twice. It returns nil when the two agree.
func compareTable(label string, doc []docRow, goRows []goRow) []string {
	var out []string
	byName := make(map[string]goRow, len(goRows))
	for _, g := range goRows {
		byName[g.Name] = g
	}
	seen := map[string]bool{}
	for _, d := range doc {
		if seen[d.Name] {
			out = append(out, fmt.Sprintf("%s: `%s` is documented twice", label, d.Name))
			continue
		}
		seen[d.Name] = true
		g, ok := byName[d.Name]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s: `%s` is documented but the Go type has no such field", label, d.Name))
		case d.Type != g.Type:
			out = append(out, fmt.Sprintf("%s: `%s` is documented as type %q but the Go type is %q", label, d.Name, d.Type, g.Type))
		case d.Present != g.Present:
			out = append(out, fmt.Sprintf("%s: `%s` is documented as %q but the Go type makes it %q", label, d.Name, d.Present, g.Present))
		}
	}
	for _, g := range goRows {
		if !seen[g.Name] {
			out = append(out, fmt.Sprintf("%s: `%s` is in the Go type but not documented", label, g.Name))
		}
	}
	return out
}

// checkUntrusted returns a message for each row of event that must call its text
// untrusted and does not (R4: the diff, the file names and argv are model-written).
func checkUntrusted(event string, rows []docRow) []string {
	var out []string
	for _, want := range untrustedRows[event] {
		found := false
		for _, r := range rows {
			if r.Name == want {
				found = true
				if !strings.Contains(strings.ToLower(r.Meaning), "untrusted") {
					out = append(out, fmt.Sprintf("%s: the Meaning of `%s` must say the text is untrusted", event, want))
				}
			}
		}
		if !found {
			out = append(out, fmt.Sprintf("%s: no row `%s` to hold the untrusted note", event, want))
		}
	}
	return out
}

// toDocRows turns Go rows into doc rows, for the controls.
func toDocRows(g []goRow) []docRow {
	out := make([]docRow, len(g))
	for i, r := range g {
		out[i] = docRow{Name: r.Name, Type: r.Type, Present: r.Present, Meaning: "x", Line: i + 1}
	}
	return out
}

// ---- Samples ---------------------------------------------------------------------

// hasKey reports whether the object raw holds the key; a dotted name looks in the
// nested object, so "models.main" needs "models" to be an object with "main".
func hasKey(raw map[string]json.RawMessage, dotted string) bool {
	head, rest, nested := strings.Cut(dotted, ".")
	v, ok := raw[head]
	if !ok {
		return false
	}
	if !nested {
		return true
	}
	var sub map[string]json.RawMessage
	if json.Unmarshal(v, &sub) != nil {
		return false
	}
	return hasKey(sub, rest)
}

// checkSample checks one JSON block: it must be valid JSON; it must decode into the
// Go type with unknown fields refused; and every key in required must be present as
// a key. The presence test is on the raw keys, not on the decoded struct: after
// decoding, a missing key and a key set to a zero value look the same.
func checkSample(body string, into any, required []string) []string {
	if !json.Valid([]byte(body)) {
		return []string{"the sample is not valid JSON"}
	}
	var out []string
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		out = append(out, fmt.Sprintf("the sample does not decode into the Go type: %v", err))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return append(out, fmt.Sprintf("the sample is not a JSON object: %v", err))
	}
	for _, k := range required {
		if !hasKey(raw, k) {
			out = append(out, fmt.Sprintf("the sample has no key %q, which the table marks always", k))
		}
	}
	return out
}

// alwaysNames returns the names of the rows marked always.
func alwaysNames(rows []docRow) []string {
	var out []string
	for _, r := range rows {
		if r.Present == "always" {
			out = append(out, r.Name)
		}
	}
	return out
}

// jsonBlocks returns the json blocks of a section.
func jsonBlocks(s docSection) []fencedBlock {
	var out []fencedBlock
	for _, b := range s.Blocks {
		if b.Lang == "json" {
			out = append(out, b)
		}
	}
	return out
}

// invalidJSONBlocks returns a message for each fenced json block of the page that is
// not valid JSON, wherever the block sits. The field tests read only the samples under
// their own headings, so a json block under any other heading (a line of the session
// file, say) would otherwise go unchecked. It also returns how many json blocks it read,
// so a caller can require a floor.
func invalidJSONBlocks(secs []docSection) (problems []string, read int) {
	for _, s := range secs {
		for _, b := range jsonBlocks(s) {
			read++
			if !json.Valid([]byte(b.Body)) {
				problems = append(problems, fmt.Sprintf("the json block at line %d (under %q) is not valid JSON", b.Line, s.Heading))
			}
		}
	}
	return problems, read
}

// ---- The tests -------------------------------------------------------------------

// TestPayloadFieldsAreDocumented checks the five payload tables of doc/hooks.md
// against the Go payload types, in both directions, with type and presence; the
// untrusted note on the model-written fields; and the JSON samples under each event.
func TestPayloadFieldsAreDocumented(t *testing.T) {
	secs := scanDoc(readDoc(t))

	var commonDoc []docRow
	t.Run("common", func(t *testing.T) {
		sec, ok := findSection(secs, headingCommon)
		if !ok {
			t.Fatalf("%s has no heading %q", docPath, headingCommon)
		}
		rows, problems := sec.rows()
		for _, p := range problems {
			t.Error(p)
		}
		commonDoc = rows
		for _, m := range checkEmbedded(reflect.TypeOf(Common{}), nil) {
			t.Error(m)
		}
		goRows, err := payloadRows(reflect.TypeOf(Common{}), "")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range compareTable("common", rows, goRows) {
			t.Error(m)
		}
	})

	for _, ev := range sortedEvents() {
		t.Run(ev, func(t *testing.T) {
			sec, ok := findSection(secs, payloadHeading(ev))
			if !ok {
				t.Fatalf("%s has no heading %q", docPath, payloadHeading(ev))
			}
			rows, problems := sec.rows()
			for _, p := range problems {
				t.Error(p)
			}
			for _, m := range checkEmbedded(eventPayloads[ev], []string{"Common"}) {
				t.Error(m)
			}
			goRows, err := payloadRows(eventPayloads[ev], "")
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range compareTable(ev, rows, goRows) {
				t.Error(m)
			}
			for _, m := range checkUntrusted(ev, rows) {
				t.Error(m)
			}

			// A sample is a whole payload, so it must hold the common keys marked
			// always as well as the event's own.
			required := append(alwaysNames(commonDoc), alwaysNames(rows)...)
			samples := jsonBlocks(sec)
			if len(samples) == 0 {
				t.Errorf("%s: the section has no json sample", ev)
			}
			for _, b := range samples {
				into := reflect.New(eventPayloads[ev]).Interface()
				for _, m := range checkSample(b.Body, into, required) {
					t.Errorf("%s: sample at line %d: %s", ev, b.Line, m)
				}
			}
		})
	}
}

// TestResponseFieldsAreDocumented checks the response table against rawSessionStart,
// the wire type of a session_start response. It reads the unexported type on purpose:
// the exported SessionStartResponse has no tags and is not the wire shape. The sample
// under the heading must decode into the wire type.
func TestResponseFieldsAreDocumented(t *testing.T) {
	secs := scanDoc(readDoc(t))
	sec, ok := findSection(secs, headingResponse)
	if !ok {
		t.Fatalf("%s has no heading %q", docPath, headingResponse)
	}
	rows, problems := sec.rows()
	for _, p := range problems {
		t.Error(p)
	}
	goRows, err := responseRows(reflect.TypeOf(rawSessionStart{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range compareTable("response session_start", rows, goRows) {
		t.Error(m)
	}
	samples := jsonBlocks(sec)
	if len(samples) == 0 {
		t.Error("the response section has no json sample")
	}
	for _, b := range samples {
		// Every response field is sometimes, so no key is required.
		for _, m := range checkSample(b.Body, &rawSessionStart{}, nil) {
			t.Errorf("response sample at line %d: %s", b.Line, m)
		}
	}
}

// TestDocFieldChecker is the control for the two tests above. It breaks the checker
// in memory, so that each direction is shown to fail on every run, and it checks the
// unmodified case passes, so the controls cannot pass vacuously.
func TestDocFieldChecker(t *testing.T) {
	cfRows, err := payloadRows(reflect.TypeOf(CommandFinished{}), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfRows) < 4 {
		t.Fatalf("CommandFinished gave %d rows, want at least 4", len(cfRows))
	}
	clone := func() []docRow { return toDocRows(cfRows) }

	t.Run("agrees", func(t *testing.T) {
		if got := compareTable("x", clone(), cfRows); len(got) != 0 {
			t.Fatalf("unmodified rows gave %v", got)
		}
	})
	t.Run("row removed", func(t *testing.T) {
		got := compareTable("x", clone()[1:], cfRows)
		if len(got) != 1 || !strings.Contains(got[0], "in the Go type but not documented") {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("row added", func(t *testing.T) {
		got := compareTable("x", append(clone(), docRow{Name: "bogus", Type: "string", Present: "always"}), cfRows)
		if len(got) != 1 || !strings.Contains(got[0], "documented but the Go type has no such field") {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("type changed", func(t *testing.T) {
		d := clone()
		d[0].Type = "boolean"
		got := compareTable("x", d, cfRows)
		if len(got) != 1 || !strings.Contains(got[0], "documented as type") {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("presence changed", func(t *testing.T) {
		d := clone()
		d[0].Present = "sometimes"
		got := compareTable("x", d, cfRows)
		if len(got) != 1 || !strings.Contains(got[0], "makes it") {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("row twice", func(t *testing.T) {
		d := clone()
		got := compareTable("x", append(d, d[0]), cfRows)
		if len(got) != 1 || !strings.Contains(got[0], "documented twice") {
			t.Fatalf("got %v", got)
		}
	})

	t.Run("go kinds", func(t *testing.T) {
		if _, err := payloadRows(reflect.TypeOf(struct {
			M map[string]string `json:"m"`
		}{}), ""); err == nil || !strings.Contains(err.Error(), "unmapped kind") {
			t.Errorf("a map field gave %v, want an unmapped kind error", err)
		}
		if _, err := responseRows(reflect.TypeOf(struct {
			N int `json:"n"`
		}{})); err == nil || !strings.Contains(err.Error(), "unmapped response kind") {
			t.Errorf("an int response field gave %v, want an unmapped response kind error", err)
		}
		// The payload tables: omitempty is "sometimes", a nested struct gives dotted rows.
		end, err := payloadRows(reflect.TypeOf(SessionEnd{}), "")
		if err != nil {
			t.Fatal(err)
		}
		if !containsRow(end, goRow{"cost_usd", "number", "sometimes"}) || !containsRow(end, goRow{"turns", "integer", "always"}) {
			t.Errorf("session_end rows = %+v", end)
		}
		start, err := payloadRows(reflect.TypeOf(SessionStart{}), "")
		if err != nil {
			t.Fatal(err)
		}
		if !containsRow(start, goRow{"models", "object", "always"}) || !containsRow(start, goRow{"models.fallback", "array of strings", "always"}) {
			t.Errorf("session_start rows = %+v", start)
		}
		if containsRow(start, goRow{"version", "integer", "always"}) {
			t.Errorf("the common fields leaked into the session_start rows: %+v", start)
		}
	})

	t.Run("response rule", func(t *testing.T) {
		got, err := responseRows(reflect.TypeOf(rawSessionStart{}))
		if err != nil {
			t.Fatal(err)
		}
		want := []goRow{{"context", "string", "sometimes"}, {"deny", "array of strings", "sometimes"}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("responseRows(rawSessionStart) = %+v, want %+v", got, want)
		}
		d := toDocRows(want)
		d[0].Present = "always"
		if m := compareTable("response", d, want); len(m) != 1 || !strings.Contains(m[0], "makes it") {
			t.Errorf("context marked always gave %v, want one presence mismatch", m)
		}
		// The behaviour that makes "sometimes" true: a hook may print nothing, or {}.
		for _, out := range []string{"", "  \n", "{}"} {
			if _, err := ParseSessionStart([]byte(out)); err != nil {
				t.Errorf("ParseSessionStart(%q) = %v, want no error", out, err)
			}
		}
	})

	t.Run("the real page", func(t *testing.T) {
		text := readDoc(t)
		secs := scanDoc(text)
		headings := []string{headingCommon}
		for _, ev := range sortedEvents() {
			headings = append(headings, payloadHeading(ev))
		}
		total := 0
		for _, h := range headings {
			sec, ok := findSection(secs, h)
			if !ok {
				t.Fatalf("no heading %q", h)
			}
			rows, _ := sec.rows()
			total += len(rows)
		}
		goTotal := 0
		cr, _ := payloadRows(reflect.TypeOf(Common{}), "")
		goTotal += len(cr)
		for _, ev := range sortedEvents() {
			r, _ := payloadRows(eventPayloads[ev], "")
			goTotal += len(r)
		}
		// A floor: a parser that finds nothing cannot pass.
		if total < goTotal || total == 0 {
			t.Errorf("the parser read %d rows from the five payload tables, the Go types have %d", total, goTotal)
		}
		// The page with one heading removed in memory has a missing heading.
		cut := strings.Replace(text, headingCommon+"\n", "", 1)
		if cut == text {
			t.Fatal("the control found no common heading to remove")
		}
		if _, ok := findSection(scanDoc(cut), headingCommon); ok {
			t.Error("a page with the common heading removed still has it")
		}
	})

	t.Run("parser", func(t *testing.T) {
		text := "# T\n\n### H\n\n| Field | Type | Present | Meaning |\n|---|---|---|---|\n| `a` | string | always | x |\n" +
			"A prose line naming `b`.\n```sh\n# not a heading\n| `c` | string | always | y |\n```\n| `d` | string | always |\n"
		sec, ok := findSection(scanDoc(text), "### H")
		if !ok {
			t.Fatal("no section")
		}
		rows, problems := sec.rows()
		if len(rows) != 1 || rows[0].Name != "a" || len(problems) != 1 {
			t.Errorf("rows = %+v, problems = %v; want the one row a and one problem for the short row d", rows, problems)
		}
		if len(sec.Blocks) != 1 || sec.Blocks[0].Lang != "sh" {
			t.Errorf("blocks = %+v", sec.Blocks)
		}
	})

	t.Run("untrusted note", func(t *testing.T) {
		rows := []docRow{{Name: "files", Meaning: "paths, untrusted"}, {Name: "diff", Meaning: "the diff"}}
		got := checkUntrusted(EventPatchApplied, rows)
		if len(got) != 1 || !strings.Contains(got[0], "`diff`") {
			t.Errorf("got %v, want one message for diff", got)
		}
		if got := checkUntrusted(EventCommandFinished, nil); len(got) != 1 {
			t.Errorf("a missing argv row gave %v", got)
		}
	})

	t.Run("samples", func(t *testing.T) {
		type obj struct {
			A int `json:"a"`
		}
		if m := checkSample(`{"a": 0}`, &obj{}, []string{"a"}); len(m) != 0 {
			t.Errorf("a zero value that is present gave %v, want none", m)
		}
		if m := checkSample(`{}`, &obj{}, []string{"a"}); len(m) != 1 || !strings.Contains(m[0], "no key") {
			t.Errorf("a missing key gave %v, want one message", m)
		}
		if m := checkSample(`{"a": 1, "z": 2}`, &obj{}, nil); len(m) != 1 || !strings.Contains(m[0], "does not decode") {
			t.Errorf("an unknown key gave %v, want a decode message", m)
		}
		if m := checkSample(`{"a": `, &obj{}, nil); len(m) != 1 || !strings.Contains(m[0], "not valid JSON") {
			t.Errorf("broken JSON gave %v", m)
		}
		nested := `{"models": {"main": "m"}}`
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(nested), &raw); err != nil {
			t.Fatal(err)
		}
		if !hasKey(raw, "models.main") || hasKey(raw, "models.quick") || hasKey(raw, "nope") {
			t.Error("hasKey misreads a dotted name")
		}
		// A sample whose exit_code is zero passes, one with the key gone fails.
		cf := reflect.New(reflect.TypeOf(CommandFinished{})).Interface()
		okBody := `{"version":1,"event":"command_finished","time":"t","session_id":"s","kirsch_version":"v","repo_root":"/r","host":"h","user":"u","argv":["a"],"exit_code":0,"duration_ms":0,"approval":"policy"}`
		if m := checkSample(okBody, cf, []string{"exit_code", "duration_ms"}); len(m) != 0 {
			t.Errorf("a payload with zero values gave %v", m)
		}
		if m := checkSample(strings.Replace(okBody, `"exit_code":0,`, "", 1), cf, []string{"exit_code"}); len(m) != 1 {
			t.Errorf("a payload with exit_code removed gave %v, want one message", m)
		}
	})

	t.Run("embedded structs", func(t *testing.T) {
		for _, ev := range sortedEvents() {
			if got := checkEmbedded(eventPayloads[ev], []string{"Common"}); len(got) != 0 {
				t.Errorf("%s: the real type gave %v, want none", ev, got)
			}
		}
		if got := checkEmbedded(reflect.TypeOf(Common{}), nil); len(got) != 0 {
			t.Errorf("Common: the real type gave %v, want none", got)
		}
		got := checkEmbedded(reflect.TypeOf(withTwoEmbedded{}), []string{"Common"})
		if len(got) != 1 || !strings.Contains(got[0], "embeds SecondEmbed") {
			t.Errorf("a second embedded struct gave %v, want one message naming SecondEmbed", got)
		}
		got = checkEmbedded(reflect.TypeOf(withoutCommon{}), []string{"Common"})
		if len(got) != 1 || !strings.Contains(got[0], "does not embed Common") {
			t.Errorf("a type with no embedded Common gave %v, want one message", got)
		}
	})

	t.Run("json blocks anywhere", func(t *testing.T) {
		page := "# T\n\n### Payload fields: `x`\n\n```json\n{\"a\": 1}\n```\n\n" +
			"### Somewhere else\n\n```json\n{\"b\": }\n```\n\n```sh\n{ not json\n```\n"
		problems, read := invalidJSONBlocks(scanDoc(page))
		if read != 2 || len(problems) != 1 || !strings.Contains(problems[0], "Somewhere else") {
			t.Errorf("read %d json blocks and gave %v, want 2 read and one message naming the heading", read, problems)
		}
		good := "### H\n\n```json\n{\"a\": [1, 2]}\n```\n"
		if problems, read := invalidJSONBlocks(scanDoc(good)); read != 1 || len(problems) != 0 {
			t.Errorf("a valid block read %d and gave %v, want 1 read and none", read, problems)
		}
	})

	t.Run("table lines", func(t *testing.T) {
		good := "| A | B |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n\nprose\n"
		if p, n := tableLineProblems(good); len(p) != 0 || n != 1 {
			t.Errorf("a whole table gave %v and %d tables, want none and 1", p, n)
		}
		// The row that shipped broken: one row wrapped over two lines.
		wrapped := "| A | B |\n|---|---|\n| 1 | two (see x, and\ny) |\n| 3 | 4 |\n"
		if p, _ := tableLineProblems(wrapped); len(p) != 2 {
			t.Errorf("a wrapped row gave %v, want two messages (both halves)", p)
		}
		if p, _ := tableLineProblems("| A | B |\n|---|---|\n| 1 | 2 |\nnot a row\n"); len(p) != 1 {
			t.Errorf("a line after the rows gave %v, want one message", p)
		}
		if p, _ := tableLineProblems("A | B\n|---|---|\n| 1 | 2 |\n"); len(p) != 1 {
			t.Errorf("a broken header gave %v, want one message", p)
		}
		fenced := "```md\n| A | B |\n|---|---|\n| 1 | 2\n```\n\ntext\n"
		if p, n := tableLineProblems(fenced); len(p) != 0 || n != 0 {
			t.Errorf("a fenced table gave %v and %d tables, want none and 0", p, n)
		}
	})

	t.Run("service names and paths", func(t *testing.T) {
		for _, bad := range []string{"post to Slack", "GITHUB actions", "a Discord bot", "Jira", "PagerDuty page", "Microsoft Teams", "microsoft  teams"} {
			if len(serviceNamesIn(bad)) == 0 {
				t.Errorf("%q was not flagged", bad)
			}
		}
		for _, ok := range []string{"teams that share a repository", "steams", "a slackened rope", "teammates"} {
			if got := serviceNamesIn(ok); len(got) != 0 {
				t.Errorf("%q was flagged as %v", ok, got)
			}
		}
		// The project's own repository URL is not a service name; any other URL is.
		own := "see [ref](" + ownRepoURL + "blob/main/doc/hooks.md)"
		if got := serviceNamesIn(own); len(got) != 0 {
			t.Errorf("the project's own URL was flagged as %v", got)
		}
		for _, bad := range []string{
			"see https://github.com/other/kirsch/blob/main/x.md",
			"see https://github.com/djm56/kirsch-fork/blob/main/x.md",
			"see https://github.com/djm56/other/x.md and " + ownRepoURL + "x",
			"see https://slack.com/x",
			"see github",
		} {
			if len(serviceNamesIn(bad)) == 0 {
				t.Errorf("%q was not flagged", bad)
			}
		}
		if got := localPathsIn("see /Users/x and /home/y and /Volumes/z"); len(got) != 3 {
			t.Errorf("local paths = %v, want three", got)
		}
		if got := localPathsIn("see ${HOME}/.local/state"); len(got) != 0 {
			t.Errorf("local paths = %v, want none", got)
		}
	})
}

// SecondEmbed and the two types below stand in for a payload type that gained a
// second embedded struct, and one that lost Common. Only the control in
// TestDocFieldChecker reads them.
type SecondEmbed struct {
	Extra string `json:"extra"`
}

type withTwoEmbedded struct {
	Common
	SecondEmbed
}

type withoutCommon struct {
	Reason string `json:"reason"`
}

// containsRow reports whether rows holds r.
func containsRow(rows []goRow, r goRow) bool {
	for _, x := range rows {
		if x == r {
			return true
		}
	}
	return false
}

// eventConstants returns the value of every Event* string constant in payload.go,
// read from the source so that a constant added later is seen.
func eventConstants(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "payload.go", nil, 0)
	if err != nil {
		t.Fatalf("parse payload.go: %v", err)
	}
	var out []string
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "Event") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("constant %s: %v", name.Name, err)
				}
				out = append(out, v)
			}
		}
	}
	return out
}

// TestDocFieldsCoverEveryEvent: every Event* constant has an entry in eventPayloads
// and a payload heading in the page, no heading names an unknown event, the response
// has a table for session_start alone, and the page says that stdout is read only
// for that event.
func TestDocFieldsCoverEveryEvent(t *testing.T) {
	text := readDoc(t)
	secs := scanDoc(text)

	consts := eventConstants(t)
	if len(consts) < 4 {
		t.Fatalf("found %d Event constants in payload.go, want at least 4", len(consts))
	}
	known := map[string]bool{}
	for _, ev := range consts {
		known[ev] = true
		if _, ok := eventPayloads[ev]; !ok {
			t.Errorf("event %q has no entry in eventPayloads (and so no payload type to check)", ev)
		}
		if _, ok := findSection(secs, payloadHeading(ev)); !ok {
			t.Errorf("%s has no heading %q", docPath, payloadHeading(ev))
		}
	}
	for ev := range eventPayloads {
		if !known[ev] {
			t.Errorf("eventPayloads names %q, which is not an Event constant in payload.go", ev)
		}
	}

	responses := 0
	for _, s := range secs {
		switch {
		case strings.HasPrefix(s.Heading, headingPayload):
			name := strings.Trim(strings.TrimPrefix(s.Heading, headingPayload), "`")
			if name != "common" && !known[name] {
				t.Errorf("heading %q names no event", s.Heading)
			}
		case strings.HasPrefix(s.Heading, headingRespPfx):
			responses++
			if s.Heading != headingResponse {
				t.Errorf("heading %q: only session_start has a response table", s.Heading)
			}
		}
	}
	if responses != 1 {
		t.Errorf("found %d response tables, want exactly one", responses)
	}
	if !strings.Contains(text, stdoutSentence) {
		t.Errorf("%s does not say %q", docPath, stdoutSentence)
	}
}

// TestHooksDocHasOneExample: the page has exactly one "## Example" heading, and
// under it one sh block and one toml block.
func TestHooksDocHasOneExample(t *testing.T) {
	secs := scanDoc(readDoc(t))
	n := 0
	var sh, toml int
	in := false
	for _, s := range secs {
		if strings.HasPrefix(s.Heading, "## ") && !strings.HasPrefix(s.Heading, "### ") {
			in = s.Heading == "## Example"
			if in {
				n++
			}
		}
		if !in {
			continue
		}
		for _, b := range s.Blocks {
			switch b.Lang {
			case "sh":
				sh++
			case "toml":
				toml++
			}
		}
	}
	if n != 1 {
		t.Fatalf("the page has %d \"## Example\" headings, want exactly one", n)
	}
	if sh != 1 || toml != 1 {
		t.Errorf("the example holds %d sh and %d toml blocks, want one of each", sh, toml)
	}
}

// TestHooksDocJSONBlocksAreValid: every fenced json block of the page is valid JSON,
// wherever it sits. The samples under the field headings are also decoded into the Go
// types by the field tests; this one covers the rest, such as the lines of the session
// file. The floor is the five samples under the field headings, so a scan that read
// nothing cannot pass.
func TestHooksDocJSONBlocksAreValid(t *testing.T) {
	problems, read := invalidJSONBlocks(scanDoc(readDoc(t)))
	for _, p := range problems {
		t.Error(p)
	}
	if want := len(eventPayloads) + 1; read < want {
		t.Errorf("read %d json blocks, want at least %d (one under each field heading)", read, want)
	}
}

// serviceName matches the name of a particular service, on word boundaries and
// without regard to case. "teams" alone is an ordinary English word, so Microsoft
// Teams is matched by its two-word name; internal/config's TestHooksNoServiceNames
// checks Go source, where the bare word is safe.
var serviceName = regexp.MustCompile(`(?i)\b(?:slack|github|discord|jira|pagerduty|microsoft\s+teams)\b`)

// localPath matches a path that would be a person's own machine.
var localPath = regexp.MustCompile(`/Users/|/Volumes/|/home/`)

// ownRepoURL is the project's own repository URL prefix, exactly as the sibling wiki
// pages write it (doc/wiki/Configuration.md links "<prefix>blob/main/doc/..."). The
// trailing slash is part of it, so a different repository whose name only begins
// with "kirsch" is not covered. It is the only text the service check ignores.
const ownRepoURL = "https://github.com/djm56/kirsch/"

// serviceNamesIn returns each service name found in text, after the project's own
// repository URL prefix is removed. A service name in any other URL is still found.
func serviceNamesIn(text string) []string {
	return serviceName.FindAllString(strings.ReplaceAll(text, ownRepoURL, ""), -1)
}

// tableSeparator matches a Markdown table's header separator row, "|---|:--:|".
var tableSeparator = regexp.MustCompile(`^\|(?:\s*:?-+:?\s*\|)+$`)

// tableLineProblems checks the table blocks of a page, reading code fences so that
// a fenced "|" line is not a table. A block runs from the header row (the line before
// the separator row) to the first blank line. In GitHub Markdown a line that follows
// table rows without a blank line becomes a row of its own, so a row wrapped over two
// lines silently breaks the table: every line of the block must start and end with
// "|". It returns one message per bad line, and the number of tables it read.
func tableLineProblems(page string) (problems []string, tables int) {
	lines := strings.Split(page, "\n")
	inFence, inTable := false, false
	bad := func(i int) {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") {
			problems = append(problems, fmt.Sprintf("line %d: a table line must start and end with \"|\": %q", i+1, trimmed))
		}
	}
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			inFence, inTable = !inFence, false
		case inFence:
		case trimmed == "":
			inTable = false
		case inTable:
			bad(i)
		case tableSeparator.MatchString(trimmed):
			inTable = true
			tables++
			if i > 0 && strings.TrimSpace(lines[i-1]) != "" {
				bad(i - 1)
			}
		}
	}
	return problems, tables
}

// TestHooksDocTablesAreWellFormed: every table of both hooks pages has only whole
// rows. The field tests read only the payload and response tables, so a row of
// another table, such as the one in "What on_error changes", was unchecked.
func TestHooksDocTablesAreWellFormed(t *testing.T) {
	for _, path := range []string{docPath, "doc/wiki/Hooks.md"} {
		data, err := os.ReadFile(filepath.Join(moduleRoot(t), filepath.FromSlash(path)))
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		problems, tables := tableLineProblems(string(data))
		for _, p := range problems {
			t.Errorf("%s: %s", path, p)
		}
		if path == docPath && tables < 6 {
			t.Errorf("%s: read %d tables, want at least the six field tables", path, tables)
		}
	}
}

// localPathsIn returns each local path prefix found in text.
func localPathsIn(text string) []string { return localPath.FindAllString(text, -1) }

// TestHooksDocNamesNoService: the hooks pages name no particular service and no
// local path (the milestone's ground rule: hooks are a general feature). Both pages
// are required: a missing one fails the test. The optional flag stays so that a
// page that is ever made optional again is a one-word change.
func TestHooksDocNamesNoService(t *testing.T) {
	pages := []struct {
		path     string
		optional bool // the file may not exist yet
	}{
		{docPath, false},
		{"doc/wiki/Hooks.md", false}, // created by m85-d10 step 4c; required from then on
	}
	for _, pg := range pages {
		data, err := os.ReadFile(filepath.Join(moduleRoot(t), filepath.FromSlash(pg.path)))
		if errors.Is(err, fs.ErrNotExist) && pg.optional {
			t.Logf("%s does not exist yet", pg.path)
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", pg.path, err)
		}
		for _, name := range serviceNamesIn(string(data)) {
			t.Errorf("%s names a service: %q", pg.path, name)
		}
		for _, p := range localPathsIn(string(data)) {
			t.Errorf("%s holds a local path: %q", pg.path, p)
		}
	}
}
