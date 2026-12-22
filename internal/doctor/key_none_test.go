package doctor

import (
	"strings"
	"testing"

	"github.com/djm56/kirsch/internal/config"
)

// TestKeyResultAuthNoneIsOK: an auth = "none" endpoint needs no key, so the
// result is OK and says so, with no variable set and with an api_key_env that
// is not a valid variable name.
func TestKeyResultAuthNoneIsOK(t *testing.T) {
	none := func(string) string { return "" }
	for _, env := range []string{"", "not a name!"} {
		ep := config.EndpointConfig{Auth: "none", APIKeyEnv: env}
		r := keyResult("local", ep, none)
		if r.Status != StatusOK {
			t.Errorf("api_key_env %q: status = %v, want OK (%s)", env, r.Status, r.Detail)
		}
		if !strings.Contains(r.Detail, "no key needed") {
			t.Errorf("api_key_env %q: detail %q does not say no key is needed", env, r.Detail)
		}
	}
}
