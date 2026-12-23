package provider

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// The wire-format names an endpoint's `api` key may hold (ADR 0011, Decision
// item 1). Each names one adapter package.
const (
	// APIAnthropicMessages is the Messages format (internal/provider/anthropic).
	// It is what an endpoint without an `api` key uses.
	APIAnthropicMessages = "anthropic-messages"
	// APIOpenAIChat is the Chat Completions format (internal/provider/openaichat).
	APIOpenAIChat = "openai-chat"
)

// apiNames is the one list of valid `api` values. APINames returns a copy.
var apiNames = []string{APIAnthropicMessages, APIOpenAIChat}

// APINames returns the valid `api` values, in a stable order. Config validation
// checks against it and so does Registry.Register, which is what keeps one list.
func APINames() []string {
	return slices.Clone(apiNames)
}

// ValidAPI reports whether name is one of the valid `api` values. The empty
// string is not valid here: the caller applies the default first.
func ValidAPI(name string) bool {
	return slices.Contains(apiNames, name)
}

// BuildOptions is everything an adapter's constructor may need, in neutral
// terms. A field an adapter has no use for is ignored by it: the Chat
// Completions adapter makes one attempt, so MaxAttempts means nothing to it.
//
// Logger is an any so this package needs no import of internal/telemetry; the
// adapter's builder asserts the type it was registered to receive.
type BuildOptions struct {
	Endpoint      string        // endpoint name
	BaseURL       string        // the endpoint's base_url
	Auth          string        // "x-api-key" or "bearer"
	APIKey        string        // the resolved key; never logged
	KeyEnv        string        // the NAME of the variable holding the key
	PromptCaching bool          // the endpoint's prompt_caching
	Version       string        // Kirsch version
	SessionID     string        // session id
	MaxAttempts   int           // provider.retry_attempts
	IdleTimeout   time.Duration // provider.request_timeout_seconds
	Logger        any           // the app's *telemetry.Logger, or nil
	HTTPClient    *http.Client  // the client both adapters send requests with (offline mode: the guarded one); nil: the adapter makes its own
}

// Builder constructs a Provider for one wire format.
type Builder func(BuildOptions) (Provider, error)

// Registry maps an `api` name to the Builder of its adapter.
//
// Design (ADR 0011): internal/provider cannot import the adapter packages,
// because they import it, so the registry cannot hold the constructors itself.
// This package therefore owns the names (APINames, one list that internal/config
// validates against without importing any adapter) and the Registry type, and
// the composition root (internal/app) builds a Registry and registers each
// adapter's Builder explicitly. There is no init() registration: an adapter that
// nobody imports would silently be missing from a binary, whereas an explicit
// call fails a test (the app checks every name is registered) and cannot differ
// between cmd/kirsch, cmd/kirsch-probe and the tests. The alternative of a global
// registry filled by each adapter's init() has exactly that hidden-link-time
// dependency; the alternative of the app holding its own name-to-constructor map
// would make a second list of names.
//
// A Registry is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	builders map[string]Builder
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{builders: map[string]Builder{}}
}

// Register adds b as the builder for api. It returns an error when api is not
// one of APINames, when b is nil, or when api is already registered.
func (r *Registry) Register(api string, b Builder) error {
	if !ValidAPI(api) {
		return fmt.Errorf("provider: cannot register unknown api %q (allowed: %s)", api, strings.Join(apiNames, ", "))
	}
	if b == nil {
		return fmt.Errorf("provider: nil builder for api %q", api)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.builders[api]; dup {
		return fmt.Errorf("provider: api %q is already registered", api)
	}
	r.builders[api] = b
	return nil
}

// Names returns the registered api names, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.builders))
	for n := range r.builders {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Lookup returns the builder for api. The empty string means
// APIAnthropicMessages. The boolean is false when api is not registered.
func (r *Registry) Lookup(api string) (Builder, bool) {
	if api == "" {
		api = APIAnthropicMessages
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.builders[api]
	return b, ok
}

// Build constructs a Provider with the builder registered for api. It returns
// an error naming api and the registered names when there is none.
func (r *Registry) Build(api string, o BuildOptions) (Provider, error) {
	b, ok := r.Lookup(api)
	if !ok {
		return nil, fmt.Errorf("provider: no adapter registered for api %q (registered: %s)", api, strings.Join(r.Names(), ", "))
	}
	return b(o)
}
