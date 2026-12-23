package app

import (
	"sync"

	"github.com/djm56/kirsch/internal/provider"
	"github.com/djm56/kirsch/internal/provider/anthropic"
	"github.com/djm56/kirsch/internal/provider/openaichat"
	"github.com/djm56/kirsch/internal/telemetry"
)

// providerRegistry returns the process-wide adapter registry, built on first
// use. internal/app is the composition root that may import every adapter, so it
// is where each adapter's Builder is registered, explicitly and not from an
// init() (see provider.Registry). TestProviderRegistryHasEveryAPI fails if a name
// in provider.APINames has no builder here.
var providerRegistry = sync.OnceValue(newProviderRegistry)

// newProviderRegistry registers one Builder per provider.APINames entry. A
// Register error means the name list and this function disagree, a programming
// error, so it panics; the test above runs it on every `go test`.
func newProviderRegistry() *provider.Registry {
	r := provider.NewRegistry()
	for api, b := range map[string]provider.Builder{
		provider.APIAnthropicMessages: buildAnthropicMessages,
		provider.APIOpenAIChat:        buildOpenAIChat,
	} {
		if err := r.Register(api, b); err != nil {
			panic(err)
		}
	}
	return r
}

// logOf recovers the *telemetry.Logger carried in BuildOptions.Logger; nil when
// none was passed.
func logOf(o provider.BuildOptions) *telemetry.Logger {
	l, _ := o.Logger.(*telemetry.Logger)
	return l
}

// buildAnthropicMessages builds the Messages-format client with the options the
// app has always passed it.
func buildAnthropicMessages(o provider.BuildOptions) (provider.Provider, error) {
	return anthropic.New(anthropic.Options{
		MaxAttempts:   o.MaxAttempts,
		IdleTimeout:   o.IdleTimeout,
		Endpoint:      o.Endpoint,
		BaseURL:       o.BaseURL,
		Auth:          o.Auth,
		APIKey:        o.APIKey,
		KeyEnv:        o.KeyEnv,
		PromptCaching: o.PromptCaching,
		Version:       o.Version,
		SessionID:     o.SessionID,
		Log:           logOf(o),
		HTTPClient:    o.HTTPClient,
	})
}

// buildOpenAIChat builds the Chat Completions client. MaxAttempts, Auth and
// PromptCaching are not passed: the client makes one attempt per Stream, always
// sends the key as a bearer token or, with no key, no auth header at all
// (config.Validate rejects an openai-chat endpoint whose auth is "x-api-key",
// and an auth = "none" endpoint gets an empty key), and has no prompt-cache
// control.
func buildOpenAIChat(o provider.BuildOptions) (provider.Provider, error) {
	return openaichat.New(openaichat.Options{
		Endpoint:    o.Endpoint,
		BaseURL:     o.BaseURL,
		APIKey:      o.APIKey,
		KeyEnv:      o.KeyEnv,
		Version:     o.Version,
		SessionID:   o.SessionID,
		Log:         logOf(o),
		IdleTimeout: o.IdleTimeout,
		HTTPClient:  o.HTTPClient,
	})
}
