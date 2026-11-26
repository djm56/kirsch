package config

import (
	"strings"
	"testing"
)

// TestResolveModelFlag: entry point ResolveModelFlag. An endpoint name and an
// "endpoint/model" form with the endpoint's own model resolve to the endpoint;
// an unknown endpoint, a mismatched model and empty text are errors that name
// --model. The "slash" endpoint's model id holds a "/" so the split is not at
// the first one. Endpoints "a" and "a/b" both prefix "a/b/m": the "a" candidate
// does not match, and the resolution moves on to "a/b".
func TestResolveModelFlag(t *testing.T) {
	cfg := Defaults()
	cfg.Provider.Endpoints["slash"] = EndpointConfig{Model: "vendor/big-1"}
	// "a" and "a/b" are both endpoint names and "a" sorts first, so "a/b/m" is
	// "a" with rest "b/m" (not a's model) before it is "a/b" with rest "m".
	cfg.Provider.Endpoints["a"] = EndpointConfig{Model: "am"}
	cfg.Provider.Endpoints["a/b"] = EndpointConfig{Model: "m"}

	for _, tc := range []struct {
		name    string
		raw     string
		want    string
		wantErr string
	}{
		{"endpoint name", "anthropic", "anthropic", ""},
		{"endpoint and its model", "anthropic/claude-sonnet-5-5", "anthropic", ""},
		{"model id holding a slash", "slash/vendor/big-1", "slash", ""},
		{"endpoint whose name prefixes another", "a/b/m", "a/b", ""},
		{"shorter endpoint and its model (control)", "a/am", "a", ""},
		{"no prefix matches the model", "a/b/zz", "", "is not the model of endpoint \"a\""},
		{"model of another endpoint", "anthropic/minimax-m3", "", "is not the model of endpoint \"anthropic\""},
		{"unknown endpoint", "nope", "", "unknown endpoint"},
		{"unknown endpoint with a model", "nope/minimax-m3", "", "unknown endpoint"},
		{"empty", "", "", "empty"},
		{"blank", "  ", "", "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveModelFlag(cfg, tc.raw)
			if tc.wantErr == "" {
				if err != nil || got != tc.want {
					t.Fatalf("ResolveModelFlag(%q) = %q, %v; want %q, nil", tc.raw, got, err, tc.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("ResolveModelFlag(%q) = %q, nil; want an error", tc.raw, got)
			}
			if !strings.Contains(err.Error(), "--model") || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q; want it to name --model and contain %q", err, tc.wantErr)
			}
		})
	}
}
