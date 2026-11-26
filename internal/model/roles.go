package model

import (
	"fmt"
)

// Role names a key of the [models] table in the config. Roles.Endpoint and
// Resolve map a Role to the endpoint name assigned to it.
type Role string

const (
	// RoleMain is the [models].main key. Endpoint returns Roles.Main for it.
	RoleMain Role = "main"
	// RoleCompact is the [models].compact key. Endpoint returns Roles.Compact
	// for it, or Roles.Main when Compact is empty. `kirsch models` passes it to
	// place the role on an endpoint, and compactEndpointOf in internal/app passes
	// it, with the session's effective main as Roles.Main, to choose where a
	// compaction's summary request goes.
	RoleCompact Role = "compact"
	// RoleQuick is the [models].quick key. Endpoint returns Roles.Quick for it,
	// or Roles.Main when Quick is empty. `kirsch models` passes it to place the
	// role on an endpoint. No request's endpoint is chosen by this role.
	RoleQuick Role = "quick"
)

// Roles holds the endpoint names assigned to roles. Endpoint resolves an empty
// Compact or Quick to Main. The package is a leaf, so these are plain names;
// the config package checks that they exist.
type Roles struct {
	Main, Compact, Quick string
	// Fallback is the [models].fallback list, in the order the file gives it.
	// Neither Endpoint nor Resolve reads it; `kirsch models` lists it, and
	// App.resolveFallback reads it from the config to pick the endpoint a failed
	// main request is re-sent to.
	Fallback []string
}

// Endpoint returns the endpoint name for role. Compact and Quick return their
// own assignment when set and Main otherwise. A Role it does not know is an
// error rather than a silent default to Main.
func (r Roles) Endpoint(role Role) (string, error) {
	switch role {
	case RoleMain:
		return r.Main, nil
	case RoleCompact:
		if r.Compact != "" {
			return r.Compact, nil
		}
		return r.Main, nil
	case RoleQuick:
		if r.Quick != "" {
			return r.Quick, nil
		}
		return r.Main, nil
	}
	return "", fmt.Errorf("unknown role %q", string(role))
}

// Resolved is the outcome of resolving a role: the endpoint that serves it and
// the catalog facts for that endpoint's model.
type Resolved struct {
	Endpoint string
	Info     ModelInfo
}

// Resolve picks the endpoint for role from roles, finds its model id in
// endpointModel (endpoint name to model id), and looks the model up in cat. A
// nil cat means the embedded catalog. A role that is unknown, or an endpoint
// missing from endpointModel, is an error naming it. A model absent from the
// catalog is not an error: Lookup returns its fallback row.
func Resolve(role Role, roles Roles, endpointModel map[string]string, cat *Catalog) (Resolved, error) {
	name, err := roles.Endpoint(role)
	if err != nil {
		return Resolved{}, err
	}
	modelID, ok := endpointModel[name]
	if !ok {
		return Resolved{}, fmt.Errorf("role %q: endpoint %q does not exist", string(role), name)
	}
	if cat == nil {
		cat = Embedded()
	}
	return Resolved{Endpoint: name, Info: cat.Lookup(modelID)}, nil
}
