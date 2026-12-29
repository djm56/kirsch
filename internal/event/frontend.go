package event

// Frontend is where an App sends what it wants shown: one value per call, in the
// order the app's outbox delivers them.
//
// Every Frontend: Send is called from the app's outbox goroutine only, never
// concurrently with itself and never from the event loop, and must not call back
// into the App. Values it does not know are ignored.
//
// A HeadlessFrontend also keeps the shutdown contract: Send returns in bounded
// time, a Send after Close returns at once and delivers nothing, and Close
// returns in bounded time. The TUI's frontend (tui.NewFrontend) is exempt: its
// Send is tea.Program.Send, which blocks once the program has stopped reading,
// and App.Close's bounded wait is what keeps that from hanging the process.
type Frontend interface {
	// Send delivers one event. A headless Send that hangs would hold the app's
	// generation read lock and block every tool goroutine waiting on delivery,
	// which is why the headless contract bounds it.
	Send(msg any)
	// Close is called once by App.CloseFrontend, normally after the last Send. A
	// frontend with buffered output flushes it. It returns the first error the
	// frontend latched, and an error for every line it accepted but did not write,
	// or nil. It does not stop the App. For a headless frontend, Close is safe to
	// call while a Send is in progress: it makes that Send return promptly without
	// delivering, and reports the line that Send held as lost.
	Close() error
}

// ApprovalDecider is implemented by a frontend that answers approvals itself
// instead of showing a card.
type ApprovalDecider interface {
	// Decide is called after the ApprovalRequested event has been handed to Send,
	// and returns the answer. answer is what the App computed for the request
	// (the approval policy file's answer, when a file is loaded). The frontend
	// may keep it or tighten it, never loosen it: it returns ApprovalOnce only
	// when answer.Verdict is ApprovalOnce. The zero answer is a denial, so a
	// caller that computed nothing gets one. The App enforces the same rule
	// itself and does not rely on the frontend. Decide must never block on
	// output, including while a Send is waiting for queue space. After Close it
	// returns a denial and writes nothing.
	Decide(req ApprovalRequested, answer ApprovalDecision) ApprovalDecision
}

// HeadlessFrontend is a Frontend that also decides approvals and keeps the
// shutdown contract of Frontend. It is the only kind of frontend App.SetHeadless
// accepts, so a headless run cannot start without something that answers
// approvals.
type HeadlessFrontend interface {
	Frontend
	ApprovalDecider
	// Emits reports whether Send would write msg as a line, or use it toward one
	// (a text delta). It is a pure function of msg's type: no lock, no side
	// effect, no output. The app asks it about each item the outbox drops during
	// shutdown, so that only a lost line, never a dropped TUI-only message, makes
	// App.CloseFrontend fail.
	Emits(msg any) bool
}

// ApprovalVerdict is what a headless frontend decided about one approval.
type ApprovalVerdict uint8

const (
	// ApprovalDeny refuses the request. It is the zero value, so an unset or
	// unknown verdict is a refusal, the restrictive default.
	ApprovalDeny ApprovalVerdict = iota
	// ApprovalOnce allows this one request.
	ApprovalOnce
	// ApprovalSession allows this request and remembers the grant for the
	// session, where the policy permits grants.
	ApprovalSession
)

// ApprovalSource says who made an ApprovalDecision.
type ApprovalSource string

const (
	// ApprovalSourcePolicyFile marks a decision made by the approval policy file.
	ApprovalSourcePolicyFile ApprovalSource = "policy-file"
	// ApprovalSourceDecider marks a decision made by the frontend itself, with no
	// policy file: the headless default, which denies.
	ApprovalSourceDecider ApprovalSource = "decider"
)

// ApprovalDecision is an answer to one approval: the Verdict, the Source that
// made it, so a later consumer (the hooks work) can tell a policy-file answer
// from the frontend's own default, and the Reason, plain text that goes into the
// approval_granted or approval_denied line. The App builds one as the answer it
// hands Decide, and a frontend returns one. The zero value is a denial with no
// source and no reason.
type ApprovalDecision struct {
	Verdict ApprovalVerdict
	Source  ApprovalSource
	// Reason says why. It may be empty. A frontend cleans it before writing it.
	Reason string
}
