package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestRunStartRefusesBadModel: entry point run with no subcommand, the normal
// start, against a real repository and the built-in config (endpoints opencode
// and anthropic). Each row is a --model value the start must refuse with an
// error naming --model, before the TUI is built: an unknown endpoint, a model
// that is not the endpoint's configured one, and an empty value.
func TestRunStartRefusesBadModel(t *testing.T) {
	repo := gitRepoOrSkip(t)
	for _, tc := range []struct {
		name string
		arg  string
	}{
		{"unknown endpoint", "--model=nope"},
		{"model that does not match", "--model=anthropic/minimax-m3"},
		{"empty value", "--model="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolatedEnv(t)
			var stdout, stderr bytes.Buffer
			err := run([]string{"--workspace", repo, tc.arg}, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), "--model") {
				t.Errorf("run = %v, want an error naming --model", err)
			}
		})
	}
}

// TestUsageTextListsModelFlag: entry point run with --help. The help text names
// --model.
func TestUsageTextListsModelFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "--model <name>") {
		t.Errorf("help lacks --model:\n%s", stdout.String())
	}
}
