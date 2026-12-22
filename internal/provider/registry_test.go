package provider

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// stubProvider is a Provider that does nothing.
type stubProvider struct{ tag string }

func (stubProvider) Stream(context.Context, Request, func(StreamEvent)) error { return nil }

// TestAPINames pins the two valid names and that the returned slice is a copy.
func TestAPINames(t *testing.T) {
	got := APINames()
	if want := []string{"anthropic-messages", "openai-chat"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("APINames = %v, want %v", got, want)
	}
	got[0] = "tampered"
	if APINames()[0] != "anthropic-messages" {
		t.Fatal("APINames shares its backing array with the caller")
	}
	if !ValidAPI("openai-chat") || ValidAPI("") || ValidAPI("gemini") {
		t.Fatal("ValidAPI wrong")
	}
}

// TestRegistryLookupAndBuild registers a builder, finds it by name, and checks
// the empty name means anthropic-messages and that options reach the builder.
func TestRegistryLookupAndBuild(t *testing.T) {
	r := NewRegistry()
	var seen BuildOptions
	if err := r.Register(APIAnthropicMessages, func(o BuildOptions) (Provider, error) {
		seen = o
		return stubProvider{tag: "a"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{APIAnthropicMessages, ""} {
		p, err := r.Build(name, BuildOptions{Endpoint: "e", BaseURL: "u"})
		if err != nil || p.(stubProvider).tag != "a" {
			t.Fatalf("Build(%q) = %v, %v", name, p, err)
		}
	}
	if seen.Endpoint != "e" || seen.BaseURL != "u" {
		t.Fatalf("builder saw %+v", seen)
	}
	if got := r.Names(); !reflect.DeepEqual(got, []string{APIAnthropicMessages}) {
		t.Fatalf("Names = %v", got)
	}
}

// TestRegistryUnknownAndDuplicate: an unregistered name errors naming it and
// the registered names; Register refuses unknown names, nil and duplicates.
func TestRegistryUnknownAndDuplicate(t *testing.T) {
	r := NewRegistry()
	ok := func(BuildOptions) (Provider, error) { return stubProvider{}, nil }
	if err := r.Register(APIOpenAIChat, ok); err != nil {
		t.Fatal(err)
	}
	_, err := r.Build(APIAnthropicMessages, BuildOptions{})
	if err == nil || !strings.Contains(err.Error(), `"anthropic-messages"`) || !strings.Contains(err.Error(), "openai-chat") {
		t.Fatalf("Build of an unregistered api: %v", err)
	}
	if _, found := r.Lookup("gemini"); found {
		t.Fatal("Lookup found an unknown name")
	}
	if err := r.Register("gemini", ok); err == nil {
		t.Fatal("Register accepted an unknown name")
	}
	if err := r.Register(APIOpenAIChat, nil); err == nil {
		t.Fatal("Register accepted a nil builder")
	}
	if err := r.Register(APIOpenAIChat, ok); err == nil {
		t.Fatal("Register accepted a duplicate")
	}
}
