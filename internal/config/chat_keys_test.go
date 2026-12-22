package config

import (
	"strings"
	"testing"
)

// chatEndpointTOML returns a complete openai-chat endpoint table named "chat"
// with extra lines appended, so a test can set thinking or prompt_caching.
func chatEndpointTOML(extra string) string {
	return `
[provider.chat]
api = "openai-chat"
base_url = "https://chat.example/v1"
auth = "bearer"
api_key_env = "CHAT_KEY"
model = "chat-model"
` + extra
}

// endpointKeyWarnings returns the WarnEndpointKeyIgnored warnings Load gives
// for the global file body.
func endpointKeyWarnings(t *testing.T, body string) []Warning {
	t.Helper()
	p := write(t, t.TempDir(), "c.toml", body)
	cfg, warns, err := Load(Options{GlobalPath: p})
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate must accept these keys, got %v", err)
	}
	var out []Warning
	for _, w := range warns {
		if w.Kind == WarnEndpointKeyIgnored {
			out = append(out, w)
		}
	}
	return out
}

// TestChatEndpointKeysWarn: thinking other than "off", and prompt_caching =
// true, each give one warning naming the endpoint and the key and saying it has
// no effect for openai-chat. Neither is an error.
func TestChatEndpointKeysWarn(t *testing.T) {
	tests := []struct {
		name, extra, wantKey, wantSub string
	}{
		{"thinking", "thinking = \"high\"\n", "provider.chat.thinking", `thinking = "high"`},
		{"prompt_caching", "prompt_caching = true\n", "provider.chat.prompt_caching", "prompt_caching = true"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws := endpointKeyWarnings(t, chatEndpointTOML(tc.extra))
			if len(ws) != 1 {
				t.Fatalf("got %d warnings, want 1: %v", len(ws), ws)
			}
			w := ws[0]
			if w.Key != tc.wantKey {
				t.Errorf("Key = %q, want %q", w.Key, tc.wantKey)
			}
			for _, sub := range []string{`"chat"`, tc.wantSub, "no effect", "openai-chat"} {
				if !strings.Contains(w.String(), sub) {
					t.Errorf("warning %q lacks %q", w.String(), sub)
				}
			}
		})
	}
}

// TestChatEndpointKeysBothWarn: both keys set give two warnings.
func TestChatEndpointKeysBothWarn(t *testing.T) {
	ws := endpointKeyWarnings(t, chatEndpointTOML("thinking = \"low\"\nprompt_caching = true\n"))
	if len(ws) != 2 {
		t.Fatalf("got %d warnings, want 2: %v", len(ws), ws)
	}
}

// TestChatEndpointKeysNoWarn: the no-op values on an openai-chat endpoint, and
// any values on an anthropic-messages endpoint, give no warning.
func TestChatEndpointKeysNoWarn(t *testing.T) {
	anthropicTOML := `
[provider.msgs]
base_url = "https://msgs.example/v1"
auth = "x-api-key"
api_key_env = "MSGS_KEY"
model = "msgs-model"
thinking = "high"
prompt_caching = true
`
	tests := []struct{ name, body string }{
		{"chat defaults", chatEndpointTOML("")},
		{"chat off and false", chatEndpointTOML("thinking = \"off\"\nprompt_caching = false\n")},
		{"anthropic-messages", anthropicTOML},
		{"built-in endpoints", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if ws := endpointKeyWarnings(t, tc.body); len(ws) != 0 {
				t.Errorf("got warnings, want none: %v", ws)
			}
		})
	}
}
