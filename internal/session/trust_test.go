package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	trustWS   = "/work/a"
	trustHash = "aaaa"
)

// TestTrustRoundTrip: a recorded hash is trusted for its workspace only, a
// second workspace is recorded beside it, and a changed hash is not trusted.
func TestTrustRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	if ok, err := IsTrusted(root, trustWS, trustHash); ok || err != nil {
		t.Fatalf("before any record: IsTrusted = %v, %v; want false, nil", ok, err)
	}
	if err := RecordTrust(root, trustWS, trustHash); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsTrusted(root, trustWS, trustHash); !ok || err != nil {
		t.Errorf("IsTrusted after record = %v, %v; want true, nil", ok, err)
	}
	if ok, _ := IsTrusted(root, trustWS, "bbbb"); ok {
		t.Error("a changed hash is trusted")
	}
	if ok, _ := IsTrusted(root, "/work/other", trustHash); ok {
		t.Error("a different workspace is trusted")
	}
	if ok, _ := IsTrusted(root, trustWS, ""); ok {
		t.Error("an empty hash is trusted")
	}

	if err := RecordTrust(root, "/work/b", "cccc"); err != nil {
		t.Fatal(err)
	}
	for ws, h := range map[string]string{trustWS: trustHash, "/work/b": "cccc"} {
		if ok, _ := IsTrusted(root, ws, h); !ok {
			t.Errorf("workspace %s lost its record after another was added", ws)
		}
	}
	// A new hash for a workspace replaces its old one.
	if err := RecordTrust(root, trustWS, "dddd"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := IsTrusted(root, trustWS, trustHash); ok {
		t.Error("the replaced hash is still trusted")
	}
	if ok, _ := IsTrusted(root, trustWS, "dddd"); !ok {
		t.Error("the new hash is not trusted")
	}
}

// TestTrustCorruptRecord: an unreadable record trusts nothing and reports an
// error, whatever it holds; a valid record beside it is the control. Recording
// over a corrupt record replaces it.
func TestTrustCorruptRecord(t *testing.T) {
	for name, body := range map[string]string{
		"not json":         `{"/work/a": "aaaa"`,
		"array":            `["/work/a"]`,
		"wrong value":      `{"/work/a": 5}`,
		"empty file":       ``,
		"trailing garbage": `{"/work/a": "aaaa"} x`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(TrustPath(root), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			ok, err := IsTrusted(root, trustWS, trustHash)
			if ok || err == nil {
				t.Errorf("IsTrusted = %v, %v; want false and an error", ok, err)
			}
			if err := RecordTrust(root, trustWS, trustHash); err != nil {
				t.Fatalf("RecordTrust over a corrupt record: %v", err)
			}
			if ok, err := IsTrusted(root, trustWS, trustHash); !ok || err != nil {
				t.Errorf("after replacing the record: IsTrusted = %v, %v; want true, nil", ok, err)
			}
		})
	}

	root := t.TempDir()
	if err := os.WriteFile(TrustPath(root), []byte(`{"/work/a": "aaaa"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsTrusted(root, trustWS, trustHash); !ok || err != nil {
		t.Errorf("control: IsTrusted on a valid record = %v, %v; want true, nil", ok, err)
	}
	if err := os.WriteFile(TrustPath(root), []byte(`null`), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsTrusted(root, trustWS, trustHash); ok || err != nil {
		t.Errorf("a null record: IsTrusted = %v, %v; want false, nil", ok, err)
	}
}

// TestTrustPermissions: the record is mode 0600, a data root the call creates is
// mode 0700, and an existing data root keeps the mode it had.
func TestTrustPermissions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "new", "data")
	if err := RecordTrust(root, trustWS, trustHash); err != nil {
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
	if err := RecordTrust(existing, trustWS, trustHash); err != nil {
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
	if err := RecordTrust(root, trustWS, trustHash); err != nil {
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
	if err := RecordTrust(root, "/work/b", "cccc"); err == nil {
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
	if ok, _ := IsTrusted(root, "/work/b", "cccc"); ok {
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

// TestRecordTrustRefusesEmpty: an empty workspace or hash records nothing.
func TestRecordTrustRefusesEmpty(t *testing.T) {
	root := t.TempDir()
	for _, tc := range [][2]string{{"", trustHash}, {trustWS, ""}} {
		if err := RecordTrust(root, tc[0], tc[1]); err == nil {
			t.Errorf("RecordTrust(%q, %q) returned nil", tc[0], tc[1])
		}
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
