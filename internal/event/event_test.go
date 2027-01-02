package event

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// all holds a zero value of every exported struct type in the package. A type
// added to the package without an entry here is caught by TestAllIsComplete.
var all = []any{
	ToolStarted{},
	ToolTarget{},
	ToolCompleted{},
	CommandOutputChunk{},
	Error{},
	Notice{},
	ApprovalRequested{},
	AssistantTextDelta{},
	ThinkingDelta{},
	Usage{},
	SessionUsage{},
	ModelChanged{},
	AgentChanged{},
	Budget{},
	TurnComplete{},
	TurnError{},
	TurnCancelled{},
	Compacting{},
	SessionCompacted{},
	StatusWarning{},
	AssistantText{},
	ApprovalDenied{},
	ApprovalGranted{},
	SessionStarted{},
	WorktreeInfo{},
	SessionEnded{},
	Activity{},
	ContextAdded{},
	ReadOnly{},
	PatchProposed{},
	Nudge{},
}

// snake matches a snake_case json tag name.
var snake = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// sourceFiles parses the package's non-test Go files, with comments.
// Reflection cannot enumerate a package's types or read its docblocks, so the
// source is read.
func sourceFiles(t *testing.T) []*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", n, err)
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Fatal("no source files found")
	}
	return files
}

// seamTypes are the exported struct types of frontend.go. They belong to the
// Frontend seam, not to the stream: no frontend sends them as events and they
// carry no json tags, so the event-shape tests leave them out. The docblock test
// still covers them.
var seamTypes = map[string]bool{"ApprovalDecision": true}

// structTypeNames lists the exported struct types the package declares as
// events: every one except the seam types.
func structTypeNames(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, f := range sourceFiles(t) {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts := s.(*ast.TypeSpec)
				if _, isStruct := ts.Type.(*ast.StructType); isStruct && ts.Name.IsExported() && !seamTypes[ts.Name.Name] {
					names = append(names, ts.Name.Name)
				}
			}
		}
	}
	return names
}

// TestAllIsComplete keeps the list above honest: every exported struct type in
// the package is in it, and nothing else is.
func TestAllIsComplete(t *testing.T) {
	inList := map[string]bool{}
	for _, v := range all {
		inList[reflect.TypeOf(v).Name()] = true
	}
	declared := map[string]bool{}
	for _, n := range structTypeNames(t) {
		declared[n] = true
		if !inList[n] {
			t.Errorf("type %s is declared in the package but missing from the test's list", n)
		}
	}
	for n := range inList {
		if !declared[n] {
			t.Errorf("the test's list names %s, which the package does not declare", n)
		}
	}
	if len(declared) != 31 {
		t.Errorf("package declares %d exported struct types, want 31 (20 moved, 9 new, PatchProposed of m8-d4, WorktreeInfo of m8-d5, Nudge of m8-d8 the latest)", len(declared))
	}
}

// optionalNested lists the only fields allowed to be a pointer to a plain
// struct that is left out of the line when nil (m8-d5): the decision on record
// that a run with no worktree writes the line it always wrote. The tag must be
// the field's snake_case name followed by ",omitempty", and the pointed-to type
// is in the all list, so its own fields are checked as plain too.
var optionalNested = map[string]reflect.Type{
	"SessionStarted.Worktree": reflect.TypeOf(&WorktreeInfo{}),
}

// TestEventsArePlain fails on a field that is not one of the kinds a JSON
// frontend and the schema generator can handle: strings, ints, floats, bools,
// []string and time.Duration. A field of any other kind (a map, a pointer, an
// interface, a nested struct) needs a decision, not a silent addition; the one
// decision so far is in optionalNested. It also requires every field to be
// exported and tagged with a snake_case name, with no option such as omitempty
// (again except optionalNested), and the names within a type to be distinct.
func TestEventsArePlain(t *testing.T) {
	durationType := reflect.TypeOf(time.Duration(0))
	for _, v := range all {
		rt := reflect.TypeOf(v)
		seen := map[string]bool{}
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if !f.IsExported() {
				t.Errorf("%s.%s is unexported: an event holds only exported fields", rt.Name(), f.Name)
			}
			tag, ok := f.Tag.Lookup("json")
			if !ok {
				t.Errorf("%s.%s has no json tag", rt.Name(), f.Name)
				continue
			}
			if want, nested := optionalNested[rt.Name()+"."+f.Name]; nested {
				name, opt, _ := strings.Cut(tag, ",")
				if f.Type != want || opt != "omitempty" || !snake.MatchString(name) {
					t.Errorf("%s.%s must be %s with a snake_case name and ,omitempty; got %s, tag %q", rt.Name(), f.Name, want, f.Type, tag)
				}
				if seen[name] {
					t.Errorf("%s: json name %q used twice", rt.Name(), name)
				}
				seen[name] = true
				continue
			}
			if !snake.MatchString(tag) {
				t.Errorf("%s.%s json tag %q is not snake_case (or carries an option)", rt.Name(), f.Name, tag)
			}
			if seen[tag] {
				t.Errorf("%s: json name %q used twice", rt.Name(), tag)
			}
			seen[tag] = true
			if !plainKind(f.Type, durationType) {
				t.Errorf("%s.%s has type %s, which is not a plain event field", rt.Name(), f.Name, f.Type)
			}
		}
	}
}

// plainKind reports whether t is one of the allowed field types.
func plainKind(t, duration reflect.Type) bool {
	if t == duration {
		return true
	}
	if t.Kind() == reflect.Slice {
		return t.Elem().Kind() == reflect.String
	}
	return plainScalar[t.Kind()]
}

// plainScalar is the set of scalar kinds an event field may have.
var plainScalar = map[reflect.Kind]bool{
	reflect.String: true, reflect.Bool: true,
	reflect.Int: true, reflect.Int8: true, reflect.Int16: true, reflect.Int32: true, reflect.Int64: true,
	reflect.Uint: true, reflect.Uint8: true, reflect.Uint16: true, reflect.Uint32: true, reflect.Uint64: true,
	reflect.Float32: true, reflect.Float64: true,
}

// TestPlainKindRejects shows the check above can fail: each kind it must refuse
// is refused.
func TestPlainKindRejects(t *testing.T) {
	d := reflect.TypeOf(time.Duration(0))
	for _, bad := range []any{map[string]string{}, new(int), struct{}{}, []int{}, [2]string{}, make(chan int), func() {}, any(nil)} {
		var rt reflect.Type
		if bad == nil {
			rt = reflect.TypeOf((*any)(nil)).Elem()
		} else {
			rt = reflect.TypeOf(bad)
		}
		if plainKind(rt, d) {
			t.Errorf("plainKind accepted %s", rt)
		}
	}
}

// TestJSONShape pins the wire shape of several events, one with every kind of
// field, so a tag cannot change by accident.
func TestJSONShape(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want string
	}{
		{
			"completed",
			ToolCompleted{ID: 3, Name: "run", Target: "ls", OK: true, Elapsed: 1500 * time.Nanosecond},
			`{"id":3,"name":"run","target":"ls","ok":true,"summary":"","content":"","truncated":false,"error_kind":"","error_msg":"","elapsed_ns":1500}`,
		},
		{"turn complete", TurnComplete{}, `{}`},
		{"notice", Notice{Text: "x", BeforeTool: 2}, `{"text":"x","before_tool":2}`},
		{"context added", ContextAdded{Source: "hook:a", Lines: []string{"l"}}, `{"source":"hook:a","summary":"","bytes":0,"lines":["l"]}`},
		{"session started", SessionStarted{SessionID: "s", Shadow: true}, `{"session_id":"s","endpoint":"","model":"","version":"","shadow":true}`},
		{
			"session started with a worktree",
			SessionStarted{SessionID: "s", Worktree: &WorktreeInfo{Name: "t1", Path: ".kirsch/worktrees/t1", Branch: "kirsch/t1", Base: "0123456789ab", Created: true}},
			`{"session_id":"s","endpoint":"","model":"","version":"","shadow":false,"worktree":{"name":"t1","path":".kirsch/worktrees/t1","branch":"kirsch/t1","base":"0123456789ab","created":true}}`,
		},
		{"session ended", SessionEnded{Status: "done", Turns: 2, Proposed: 1}, `{"status":"done","turns":2,"proposed":1}`},
		{
			"patch proposed",
			PatchProposed{N: 2, Paths: []string{"a.go"}, Ops: []string{"modify"}, OldPaths: []string{""}, AfterSHA256: []string{"h"}, Added: 1, Overlaps: []string{"1"}, Diff: "d", DiffBytes: 1, DiffSHA256: "x"},
			`{"n":2,"call":"","description":"","paths":["a.go"],"ops":["modify"],"old_paths":[""],"after_sha256":["h"],"added":1,"removed":0,"moves":null,"overlaps":["1"],"diff":"d","diff_bytes":1,"diff_sha256":"x"}`,
		},
		{
			"nudge",
			Nudge{Reason: "unverified_patches", Patches: 2, Command: []string{"go", "test"}},
			`{"reason":"unverified_patches","patches":2,"command":["go","test"]}`,
		},
	}
	for _, c := range cases {
		got, err := json.Marshal(c.v)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if string(got) != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// TestDocBlocksStartWithTheName fails for an exported type or constant whose
// docblock is missing or does not start with its name, as golint and go vet's
// doc checks expect, and for the package itself.
func TestDocBlocksStartWithTheName(t *testing.T) {
	hasPkgDoc := false
	for _, f := range sourceFiles(t) {
		if f.Doc != nil && strings.HasPrefix(f.Doc.Text(), "Package event ") {
			hasPkgDoc = true
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE && gd.Tok != token.CONST {
				continue
			}
			for _, s := range gd.Specs {
				var name *ast.Ident
				doc := gd.Doc
				switch sp := s.(type) {
				case *ast.TypeSpec:
					name = sp.Name
					if sp.Doc != nil {
						doc = sp.Doc
					}
				case *ast.ValueSpec:
					name = sp.Names[0]
					if sp.Doc != nil {
						doc = sp.Doc
					}
				}
				if !name.IsExported() {
					continue
				}
				if doc == nil || !strings.HasPrefix(doc.Text(), name.Name+" ") {
					t.Errorf("%s has no docblock starting with its name", name.Name)
				}
			}
		}
	}
	if !hasPkgDoc {
		t.Error(`package event has no doc comment starting "Package event "`)
	}
}

// TestApprovalDecisionZeroIsDenial: the zero ApprovalDecision, the answer a caller
// that computed nothing hands Decide, is a denial with no source and no reason,
// and it is not the zero value of any approving verdict. ApprovalDecision stays a
// seam type, with no json tags: the lines are ApprovalDenied and ApprovalGranted.
func TestApprovalDecisionZeroIsDenial(t *testing.T) {
	var z ApprovalDecision
	if z != (ApprovalDecision{Verdict: ApprovalDeny}) || z.Source != "" || z.Reason != "" {
		t.Errorf("the zero ApprovalDecision = %+v, want a denial with no source and no reason", z)
	}
	if z.Verdict == ApprovalOnce || z.Verdict == ApprovalSession {
		t.Error("the zero verdict approves")
	}
	rt := reflect.TypeOf(z)
	for i := 0; i < rt.NumField(); i++ {
		if tag := rt.Field(i).Tag.Get("json"); tag != "" {
			t.Errorf("ApprovalDecision.%s has json tag %q; it is a seam type, not a line", rt.Field(i).Name, tag)
		}
	}
	if !seamTypes["ApprovalDecision"] {
		t.Error("ApprovalDecision is not a seam type")
	}
}

// TestSeamTypesAreDeclaredAndRestrictive keeps seamTypes honest: each name in it
// is a struct the package declares, and the zero ApprovalDecision is a denial, so
// an unset answer from a frontend can never allow.
func TestSeamTypesAreDeclaredAndRestrictive(t *testing.T) {
	declared := map[string]bool{}
	for _, f := range sourceFiles(t) {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, s := range gd.Specs {
				ts := s.(*ast.TypeSpec)
				if _, isStruct := ts.Type.(*ast.StructType); isStruct {
					declared[ts.Name.Name] = true
				}
			}
		}
	}
	for n := range seamTypes {
		if !declared[n] {
			t.Errorf("seamTypes names %s, which the package does not declare as a struct", n)
		}
	}
	if (ApprovalDecision{}).Verdict != ApprovalDeny {
		t.Error("the zero ApprovalDecision is not a denial")
	}
	if ApprovalDeny != 0 {
		t.Error("ApprovalDeny is not the zero verdict")
	}
}
