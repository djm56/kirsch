package event

// The three types below are the hook points for the hooks work (M8.5). The hook
// host sends them and the TUI draws them. They are generic on purpose: no
// hook-specific type lives here. A field the hooks work needs is added to the
// struct after this lands (ReadOnly gained Source and Event in m85-d6).

// Activity tells a frontend that something the app is doing is running, or
// has stopped. Kind says what sort of activity (for example "hook"), Label
// names this one (the hook's name, say) and Active is true while it runs and
// false when it is over, which clears it.
type Activity struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Active bool   `json:"active"`
}

// ContextAdded reports that extra context was put in front of the model by
// something other than the operator. Source says where it came from (for
// example "hook:name"), Summary is the one line a frontend shows, Bytes is its
// size and Lines is the added text itself, for a frontend that offers a view
// of it.
type ContextAdded struct {
	Source  string   `json:"source"`
	Summary string   `json:"summary"`
	Bytes   int      `json:"bytes"`
	Lines   []string `json:"lines"`
}

// ReadOnly reports that the session entered or left a read-only state, in
// which the app refuses changes. Active is true on entering and false on
// leaving; Reason says why. Source names what caused it (for a hook, the hook's
// name) and Event names the event it was handling (for a hook, `patch_applied`).
// Both are empty when the sender has no more to say than Reason.
type ReadOnly struct {
	Active bool   `json:"active"`
	Reason string `json:"reason"`
	Source string `json:"source"`
	Event  string `json:"event"`
}
