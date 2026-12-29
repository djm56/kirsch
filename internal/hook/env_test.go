package hook

import (
	"reflect"
	"testing"
)

func TestScrubEnv(t *testing.T) {
	t.Parallel()
	keyVars := []string{"MODEL_PROVIDER_VAR", "", "other_provider_var"}
	cases := []struct {
		entry string
		kept  bool
	}{
		// Kept: ordinary names, and a secret whose name fits no rule (the scrub is
		// a name filter, D11).
		{"PATH=/usr/bin", true},
		{"HOME=/home/someone", true},
		{"LANG=C", true},
		{"EMPTY=", true},
		{"DATABASE_URL=scheme://user:pw@host/db", true},
		{"KEYBOARD=us", true},          // contains KEY but does not end in _KEY
		{"TOKENIZER=x", true},          // starts with TOKEN, does not end in _TOKEN
		{"MY_API_KEYS_COUNT=3", false}, // contains _API_KEY, so removed (rule 3)
		// The endpoint key variables, matched whatever the case.
		{"MODEL_PROVIDER_VAR=v", false},
		{"model_provider_var=v", false},
		{"OTHER_PROVIDER_VAR=v", false},
		// Suffix rules.
		{"SOME_TOKEN=v", false},
		{"SOME_KEY=v", false},
		{"SOME_SECRET=v", false},
		{"SOME_APIKEY=v", false},
		{"SOME_PASSWORD=v", false},
		{"SOME_CREDENTIALS=v", false},
		{"some_token=v", false},
		// Contains rule.
		{"X_API_KEY_ID=v", false},
		// Prefix rules.
		{"AWS_REGION=v", false},
		{"aws_profile=v", false},
		{"KIRSCH_EVENT=v", false},
		{"KIRSCH_ANYTHING=v", false},
		// The value is never looked at.
		{"HARMLESS=SOME_TOKEN=v", true},
		// Malformed entries are dropped.
		{"NOEQUALS", false},
		{"=value", false},
	}
	for _, tc := range cases {
		got := ScrubEnv([]string{tc.entry}, keyVars)
		if kept := len(got) == 1; kept != tc.kept {
			t.Errorf("ScrubEnv(%q) kept = %v, want %v", tc.entry, kept, tc.kept)
		}
	}
}

func TestScrubEnvKeepsOrderAndDoesNotModifyInput(t *testing.T) {
	t.Parallel()
	in := []string{"B=2", "SOME_TOKEN=x", "A=1", "A=again"}
	before := append([]string(nil), in...)

	got := ScrubEnv(in, nil)

	if want := []string{"B=2", "A=1", "A=again"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ScrubEnv = %v, want %v", got, want)
	}
	if !reflect.DeepEqual(in, before) {
		t.Errorf("ScrubEnv modified its input: %v", in)
	}
	if got := ScrubEnv(nil, nil); got == nil || len(got) != 0 {
		t.Errorf("ScrubEnv(nil) = %#v, want an empty, non-nil slice", got)
	}
}
