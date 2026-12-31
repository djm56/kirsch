package app

// The session line of a commit (m8-d9 design 5.6, step 4d).
//
// toolExecutor.Invoke learns of a commit when git_commit returns, but the agent
// writes the call's tool.completed line only after every call of the round has
// returned, when it records the round's result message. A commit line queued from
// Invoke would therefore sit before the tool.completed line of its own call. So
// Invoke only queues the commit here, and the Recorder the Agent writes through
// (commitRecorder) drains the queue right after it records a message that holds
// tool results, which puts each commit line behind the tool.completed line of its
// call.

import (
	"slices"
	"sync"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
)

// pendingCommit is a commit waiting for its session line: the store of the session
// it was made in, the turn of the call, and what git_commit reported.
type pendingCommit struct {
	store *session.Store
	turn  int
	out   tool.CommitOutcome
}

// commitQueue holds the commits whose line is not written yet. It has its own lock:
// Invoke adds to it from a tool goroutine and the Recorder drains it from the
// turn's goroutine.
type commitQueue struct {
	mu      sync.Mutex
	pending []pendingCommit
}

// add queues one commit. The outcome's file list is copied, so a later change by
// the tool cannot reach the queue.
func (q *commitQueue) add(store *session.Store, turn int, out tool.CommitOutcome) {
	out.Files = slices.Clone(out.Files)
	q.mu.Lock()
	q.pending = append(q.pending, pendingCommit{store: store, turn: turn, out: out})
	q.mu.Unlock()
}

// drain writes the line of every queued commit made in store's session, in the order
// they were queued, and empties the queue. A commit queued for another store belongs
// to a session that has ended (/new or a resume replaced the store), so it is
// dropped, never written into the new session's file.
func (q *commitQueue) drain(store *session.Store) {
	q.mu.Lock()
	pending := q.pending
	q.pending = nil
	q.mu.Unlock()
	for _, p := range pending {
		if p.store != store {
			continue
		}
		store.RecordCommit(p.turn, p.out.ID, p.out.Subject, p.out.Files)
	}
}

// commitRecorder is the agent.Recorder an Agent of this App writes through. It
// passes every record to the session store and, once a message that holds tool
// results is recorded, writes the commit lines queued by the calls of that round.
type commitRecorder struct {
	store *session.Store
	queue *commitQueue
}

// Record implements agent.Recorder.
func (r *commitRecorder) Record(kind agent.RecordKind, m agent.Message) {
	// Looked at before the store gets the message, which it may keep or change.
	hasResult := slices.ContainsFunc(m.Content, func(b agent.Block) bool { return b.Kind == agent.BlockToolResult })
	r.store.Record(kind, m)
	if hasResult {
		r.queue.drain(r.store)
	}
}
