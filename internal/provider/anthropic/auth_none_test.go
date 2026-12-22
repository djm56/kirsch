package anthropic

import "testing"

// TestClientAuthNoneSendsNoAuthHeader: auth = "none" with an empty key builds a
// client whose request carries neither x-api-key nor Authorization.
func TestClientAuthNoneSendsNoAuthHeader(t *testing.T) {
	rec := &recorder{}
	srv := serve(t, rec, sse(fixtureSSE(t)))
	c := newClient(t, srv, "anthropic", &sleeps{}, func(o *Options) {
		o.Auth = "none"
		o.APIKey = ""
		o.SessionID = ""
	})
	if _, err := run(t, c); err != nil {
		t.Fatal(err)
	}
	r, _ := rec.get(0)
	if _, has := r.Header["X-Api-Key"]; has {
		t.Error("x-api-key sent for auth = none")
	}
	if _, has := r.Header["Authorization"]; has {
		t.Error("Authorization sent for auth = none")
	}
	if r.Header.Get("Anthropic-Version") != "2023-06-01" {
		t.Errorf("anthropic-version = %q, want 2023-06-01", r.Header.Get("Anthropic-Version"))
	}
}

// TestNewEmptyKeyRefusedUnlessAuthNone: an empty key is refused for x-api-key
// and bearer, and accepted for none.
func TestNewEmptyKeyRefusedUnlessAuthNone(t *testing.T) {
	base := Options{
		Endpoint: "local", BaseURL: "https://example.com/v1", Auth: "x-api-key",
		APIKey: "", KeyEnv: "LOCAL_KEY", Version: "1",
	}
	for _, auth := range []string{"x-api-key", "bearer"} {
		o := base
		o.Auth = auth
		if c, err := New(o); err == nil || c != nil {
			t.Errorf("auth %s with an empty key accepted", auth)
		}
	}
	o := base
	o.Auth = "none"
	if _, err := New(o); err != nil {
		t.Fatalf("auth none with an empty key refused: %v", err)
	}
}
