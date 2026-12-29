//go:build unix

package hook

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// writeExecutable writes a shell script with a shebang line and the executable
// bit at path.
func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	// #nosec G306 -- a test script that has to be executable, in the test's own temp dir
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestRunRelativeArgv0IsReadFromDir pins that an argv[0] with a path separator is
// used as given and, when relative, is read from Spec.Dir, not from Kirsch's own
// working directory (the two differ here: the test runs in the package folder).
func TestRunRelativeArgv0IsReadFromDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeExecutable(t, filepath.Join(dir, "hook.sh"), "printf top")
	writeExecutable(t, filepath.Join(dir, "bin", "hook.sh"), "printf nested")

	cases := []struct {
		argv0 string
		want  string
	}{
		{"./hook.sh", "top"},
		{"bin/hook.sh", "nested"},
		{"./bin/../hook.sh", "top"},
	}
	for _, tc := range cases {
		t.Run(tc.argv0, func(t *testing.T) {
			t.Parallel()
			res := Run(context.Background(), Spec{
				Argv: []string{tc.argv0}, Dir: dir, Timeout: 10 * time.Second,
			}, Input{})
			if res.Failure != FailNone {
				t.Fatalf("run = %+v, want a clean run", res)
			}
			if got := string(res.Stdout); got != tc.want {
				t.Errorf("stdout = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestRunRefusesPathLookupInCurrentDirectory pins that a bare name that PATH
// would resolve to a file in the current directory (a "." entry) is refused with
// exec.ErrDot and not run, as os/exec does since Go 1.19. The test changes the
// process's directory and PATH, so it is not parallel.
func TestRunRefusesPathLookupInCurrentDirectory(t *testing.T) {
	cwd := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ran")
	writeExecutable(t, filepath.Join(cwd, "kirsch-dot-hook"), "touch "+marker)
	t.Chdir(cwd)
	t.Setenv("PATH", ".")

	res := Run(context.Background(), Spec{
		Argv: []string{"kirsch-dot-hook"}, Dir: t.TempDir(), Timeout: 10 * time.Second,
	}, Input{})

	if res.Failure != FailStart || !errors.Is(res.Err, exec.ErrDot) {
		t.Fatalf("run = %+v, want FailStart wrapping exec.ErrDot", res)
	}
	if exists(marker) {
		t.Error("the hook ran although its lookup came from the current directory")
	}
}
