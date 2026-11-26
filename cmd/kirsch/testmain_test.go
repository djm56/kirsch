package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolatedRoot is the temp folder TestMain created for this test run. Every
// per-user location the package's tests resolve through HOME or the XDG
// variables sits inside it.
var isolatedRoot string

// TestMain points HOME, XDG_CONFIG_HOME, XDG_DATA_HOME and XDG_STATE_HOME at a
// temp folder owned by the test run before any test starts, and removes the
// folder afterwards. No test in this package therefore reads or writes the
// user's real config, data or state folders. A test that needs different
// values still overrides them with t.Setenv, which wins for that test.
func TestMain(m *testing.M) {
	os.Exit(runIsolated(m))
}

// runIsolated sets up the temp folder and environment, runs the tests and
// returns their exit code. It is separate from TestMain so the deferred
// cleanup runs before os.Exit.
func runIsolated(m *testing.M) int {
	root, err := os.MkdirTemp("", "kirsch-cmd-test-")
	if err != nil {
		os.Stderr.WriteString("cmd/kirsch TestMain: " + err.Error() + "\n")
		return 1
	}
	defer os.RemoveAll(root)
	isolatedRoot = root

	env := map[string]string{
		"HOME":            filepath.Join(root, "home"),
		"XDG_CONFIG_HOME": filepath.Join(root, "xdg-config"),
		"XDG_DATA_HOME":   filepath.Join(root, "xdg-data"),
		"XDG_STATE_HOME":  filepath.Join(root, "xdg-state"),
	}
	for name, dir := range env {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			os.Stderr.WriteString("cmd/kirsch TestMain: " + err.Error() + "\n")
			return 1
		}
		if err := os.Setenv(name, dir); err != nil {
			os.Stderr.WriteString("cmd/kirsch TestMain: " + err.Error() + "\n")
			return 1
		}
	}
	return m.Run()
}

// TestPerUserFoldersAreIsolated asserts that, absent a per-test override, the
// home directory and each XDG folder resolve inside the folder TestMain made.
// It fails if TestMain stops replacing any of them.
func TestPerUserFoldersAreIsolated(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	got := map[string]string{
		"home":            home,
		"XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME"),
		"XDG_DATA_HOME":   os.Getenv("XDG_DATA_HOME"),
		"XDG_STATE_HOME":  os.Getenv("XDG_STATE_HOME"),
	}
	if isolatedRoot == "" {
		t.Fatal("isolatedRoot is empty: TestMain did not run")
	}
	for name, dir := range got {
		if !strings.HasPrefix(dir, isolatedRoot+string(filepath.Separator)) {
			t.Errorf("%s = %q, want a path inside %q", name, dir, isolatedRoot)
		}
	}
}
