package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/projectfiles"
)

const trustWS = "/work/a"

// mf builds a manifest from path, hash pairs.
func mf(pairs ...string) projectfiles.Manifest {
	var m projectfiles.Manifest
	for i := 0; i+1 < len(pairs); i += 2 {
		m = append(m, projectfiles.Entry{Path: pairs[i], SHA256: pairs[i+1]})
	}
	return m
}

var (
	trustManifest = mf(".kirsch/config.toml", "aaaa", ".kirsch/commands/x.md", "bbbb")
	otherManifest = mf(".kirsch/config.toml", "cccc")
)

// TestTrustRoundTrip: a recorded manifest is trusted for its workspace only, in
// any entry order, a second workspace is recorded beside it, and any difference
// (a changed hash, a file added, a file removed) is not trusted.
func TestTrustRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	if ok, err := IsTrusted(root, trustWS, trustManifest); ok || err != nil {
		t.Fatalf("before any record: IsTrusted = %v, %v; want false, nil", ok, err)
	}
	if err := RecordTrust(root, trustWS, trustManifest); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsTrusted(root, trustWS, trustManifest); !ok || err != nil {
		t.Errorf("IsTrusted after record = %v, %v; want true, nil", ok, err)
	}
	reordered := mf(".kirsch/commands/x.md", "bbbb", ".kirsch/config.toml", "aaaa")
	if ok, _ := IsTrusted(root, trustWS, reordered); !ok {
		t.Error("the same entries in another order are not trusted")
	}
	rec, err := LookupTrust(root, trustWS)
	if err != nil || !rec.Present || rec.Legacy || !rec.Manifest.Equal(trustManifest) {
		t.Errorf("LookupTrust = %+v, %v; want the recorded manifest", rec, err)
	}
	if rec.Manifest[0].Path != ".kirsch/commands/x.md" {
		t.Errorf("the stored manifest is not sorted by path: %v", rec.Manifest)
	}

	for name, current := range map[string]projectfiles.Manifest{
		"changed hash": mf(".kirsch/config.toml", "aaaa", ".kirsch/commands/x.md", "ZZZZ"),
		"file added":   append(trustManifest.Normalized(), projectfiles.Entry{Path: ".kirsch/agents/y.md", SHA256: "dddd"}),
		"file removed": mf(".kirsch/config.toml", "aaaa"),
		"renamed":      mf(".kirsch/config.toml", "aaaa", ".kirsch/commands/z.md", "bbbb"),
		"empty":        nil,
	} {
		if ok, _ := IsTrusted(root, trustWS, current); ok {
			t.Errorf("%s: trusted", name)
		}
	}
	if ok, _ := IsTrusted(root, "/work/other", trustManifest); ok {
		t.Error("a different workspace is trusted")
	}

	if err := RecordTrust(root, "/work/b", otherManifest); err != nil {
		t.Fatal(err)
	}
	for ws, m := range map[string]projectfiles.Manifest{trustWS: trustManifest, "/work/b": otherManifest} {
		if ok, _ := IsTrusted(root, ws, m); !ok {
			t.Errorf("workspace %s lost its record after another was added", ws)
		}
	}
	// A new manifest for a workspace replaces its old one.
	if err := RecordTrust(root, trustWS, otherManifest); err != nil {
		t.Fatal(err)
	}
	if ok, _ := IsTrusted(root, trustWS, trustManifest); ok {
		t.Error("the replaced manifest is still trusted")
	}
	if ok, _ := IsTrusted(root, trustWS, otherManifest); !ok {
		t.Error("the new manifest is not trusted")
	}
}

// TestTrustLegacyValue: a value in the old format (one hash string), and any
// other value that is not a manifest, trusts nothing, is not an error, is
// reported as Legacy, and is kept when another workspace is recorded. Recording
// for the same workspace replaces it.
func TestTrustLegacyValue(t *testing.T) {
	for name, body := range map[string]string{
		"string hash":     `{"/work/a": "aaaa"}`,
		"number":          `{"/work/a": 5}`,
		"null value":      `{"/work/a": null}`,
		"object":          `{"/work/a": {"path": "x"}}`,
		"entry no hash":   `{"/work/a": [{"path": "x"}]}`,
		"entry no path":   `{"/work/a": [{"sha256": "x"}]}`,
		"entry wrong key": `{"/work/a": [5]}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(TrustPath(root), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if ok, err := IsTrusted(root, trustWS, trustManifest); ok || err != nil {
				t.Errorf("IsTrusted = %v, %v; want false, nil", ok, err)
			}
			rec, err := LookupTrust(root, trustWS)
			if err != nil || !rec.Legacy || rec.Present {
				t.Errorf("LookupTrust = %+v, %v; want Legacy and no error", rec, err)
			}
			if err := RecordTrust(root, "/work/b", otherManifest); err != nil {
				t.Fatal(err)
			}
			if rec, _ := LookupTrust(root, trustWS); !rec.Legacy {
				t.Errorf("recording another workspace changed this one: %+v", rec)
			}
			if err := RecordTrust(root, trustWS, trustManifest); err != nil {
				t.Fatal(err)
			}
			if ok, err := IsTrusted(root, trustWS, trustManifest); !ok || err != nil {
				t.Errorf("after replacing: IsTrusted = %v, %v; want true, nil", ok, err)
			}
		})
	}
}

// TestTrustCorruptRecord: an unreadable record trusts nothing and reports an
// error, whatever it holds; a valid record beside it is the control. Recording
// over a corrupt record replaces it.
func TestTrustCorruptRecord(t *testing.T) {
	for name, body := range map[string]string{
		"not json":         `{"/work/a": "aaaa"`,
		"array":            `["/work/a"]`,
		"empty file":       ``,
		"trailing garbage": `{"/work/a": []} x`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(TrustPath(root), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			ok, err := IsTrusted(root, trustWS, trustManifest)
			if ok || err == nil {
				t.Errorf("IsTrusted = %v, %v; want false and an error", ok, err)
			}
			if err := RecordTrust(root, trustWS, trustManifest); err != nil {
				t.Fatalf("RecordTrust over a corrupt record: %v", err)
			}
			if ok, err := IsTrusted(root, trustWS, trustManifest); !ok || err != nil {
				t.Errorf("after replacing the record: IsTrusted = %v, %v; want true, nil", ok, err)
			}
		})
	}

	root := t.TempDir()
	body := `{"/work/a": [{"path": ".kirsch/config.toml", "sha256": "aaaa"}, {"path": ".kirsch/commands/x.md", "sha256": "bbbb"}]}`
	if err := os.WriteFile(TrustPath(root), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsTrusted(root, trustWS, trustManifest); !ok || err != nil {
		t.Errorf("control: IsTrusted on a valid record = %v, %v; want true, nil", ok, err)
	}
	if err := os.WriteFile(TrustPath(root), []byte(`null`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsTrusted(root, trustWS, trustManifest); ok || err != nil {
		t.Errorf("a null record: IsTrusted = %v, %v; want false, nil", ok, err)
	}
}

// TestTrustPermissions: the record is mode 0600, a data root the call creates is
// mode 0700, and an existing data root keeps the mode it had.
func TestTrustPermissions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "new", "data")
	if err := RecordTrust(root, trustWS, trustManifest); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(TrustPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("trust.json mode = %o, want 600", got)
	}
	di, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := di.Mode().Perm(); got != 0o700 {
		t.Errorf("created data root mode = %o, want 700", got)
	}

	existing := t.TempDir()
	if err := os.Chmod(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RecordTrust(existing, trustWS, trustManifest); err != nil {
		t.Fatal(err)
	}
	ei, _ := os.Stat(existing)
	if got := ei.Mode().Perm(); got != 0o755 {
		t.Errorf("existing data root mode = %o, want it left at 755", got)
	}
}

// TestTrustWriteIsAtomic: a failed write leaves the old record intact and no
// temporary file behind, and a successful write leaves no temporary file. The
// failure is a data root that cannot be written to.
func TestTrustWriteIsAtomic(t *testing.T) {
	root := t.TempDir()
	if err := RecordTrust(root, trustWS, trustManifest); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(TrustPath(root))
	if err != nil {
		t.Fatal(err)
	}
	assertOnlyTrustFile(t, root)

	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	if os.Geteuid() == 0 {
		t.Skip("root can write to a 0500 directory, so the failure cannot be provoked")
	}
	if err := RecordTrust(root, "/work/b", otherManifest); err == nil {
		t.Fatal("RecordTrust in an unwritable data root returned nil")
	}
	after, err := os.ReadFile(TrustPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("a failed write changed the record:\nbefore %q\nafter  %q", before, after)
	}
	assertOnlyTrustFile(t, root)
	if ok, _ := IsTrusted(root, "/work/b", otherManifest); ok {
		t.Error("the failed write left its entry trusted")
	}
}

// assertOnlyTrustFile fails when the data root holds anything but trust.json.
func assertOnlyTrustFile(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != trustFileName {
		t.Errorf("data root holds %s, want only %s", strings.Join(names, ", "), trustFileName)
	}
}

// TestRecordTrustRefusesEmpty: an empty workspace or manifest records nothing.
func TestRecordTrustRefusesEmpty(t *testing.T) {
	root := t.TempDir()
	if err := RecordTrust(root, "", trustManifest); err == nil {
		t.Error("RecordTrust with an empty workspace returned nil")
	}
	if err := RecordTrust(root, trustWS, nil); err == nil {
		t.Error("RecordTrust with an empty manifest returned nil")
	}
	if _, err := os.Stat(TrustPath(root)); !os.IsNotExist(err) {
		t.Errorf("a refused record created trust.json: %v", err)
	}
}

// TestStateRoot: the storage_dir forms the App has always resolved, now through
// session.StateRoot. "~" is expanded against HOME, a final "sessions" element is
// dropped, and an empty value is the default root.
func TestStateRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	abs := filepath.Join(t.TempDir(), "x")
	cases := []struct {
		in   string
		want string
	}{
		{"", filepath.Join(home, ".local", "share", "kirsch")},
		{"~/.local/share/kirsch/sessions", filepath.Join(home, ".local", "share", "kirsch")},
		{"~", home},
		{filepath.Join(abs, "sessions"), abs},
		{abs, abs},
		{abs + "/sub/../", abs},
	}
	for _, tc := range cases {
		got, err := StateRoot(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("StateRoot(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}
