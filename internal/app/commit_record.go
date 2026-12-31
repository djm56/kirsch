package app

// The session line of a commit (m8-d9 design 5.6, steps 4d and 4d-f).
//
// toolExecutor.Invoke learns of a commit when git_commit returns, but the agent
// writes the call's tool.completed line only after every call of the round has
// returned, when it records the round's result message. A line written from Invoke
// would therefore sit before the tool.completed line of its own call. So Invoke
// only hands the commit to its turn's turnCommits, and the line is written on the
// turn's goroutine at one of two points:
//
//   - the round point: commitRecorder, the Recorder the turn's Agent writes
//     through, drains the turn's commits right after it records a message that
//     holds tool results. This is the normal case: the line follows the
//     tool.completed lines of its round.
//   - the turn's end: RunTurn calls finish after Agent.Turn returns and before it
//     records turn.completed. finish seals the turn, waits for every git_commit call
//     of the turn to settle, and drains again.
//
// The turn's end is what closes the cancel case (review 5d, C1). When a turn is
// cancelled while git_commit runs, the agent answers the call as cancelled and
// records the round at once, without waiting for the tool's goroutine
// (agent.invokeTools). The tool may still find that its commit was made (its
// post-check runs on a context a cancel does not stop, design 3.6) and return OK
// after that record. Only finish can write that line, and it does, because it
// waits for the call. The queue is owned by one turn, so nothing can carry a commit
// into another round, turn or session, and nothing holds a store after its turn.
//
// That wait makes a cancelled turn's end slow while a commit settles, so two more
// rules keep turns apart (step 4d-fp, review 5d-f W1). RunTurn starts no turn while
// the previous one has not yet recorded turn.completed (App.openTurn), whichever
// frontend asks; and the TUI, told by App.CommitSettling that a git_commit call is
// still running when Esc is pressed, stays busy with a notice until the turn's
// ending message arrives, and an ending message never cancels a turn.

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/djm56/kirsch/internal/agent"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/tool"
)

// turnCommitsKey is the context key under which RunTurn puts a turn's turnCommits.
type turnCommitsKey struct{}

// turnCommits holds the git_commit calls of one turn and the commits whose session
// line is not written yet.
//
// RunTurn makes one per turn, once the turn number is known, and puts it in the
// turn's context and in the turn's commitRecorder. Invoke calls begin before a
// git_commit call runs and end once its outcome is known. The lines are written only
// by drain and finish, which run on the turn's goroutine, so every line is ordered
// against the turn's other lines by that goroutine alone.
//
// Invariants: every line goes to store, the store of the session the turn ran in,
// with turn as its turn number; a commit is written at most once; after finish
// returns, no call of the turn is running that could still make a commit, and begin
// refuses every new call. A nil *turnCommits is valid: begin reports true and the
// rest do nothing, which is the case of a call made outside a turn (only tests make
// one), and such a call writes no line.
type turnCommits struct {
	store *session.Store
	turn  int
	// live is the App's count of git_commit calls whose line may still have to be
	// written; Close reads it to decide whether to wait longer for in-flight turns.
	live *atomic.Int64
	// running is the App's count of git_commit calls that have begun and not yet
	// ended; CommitSettling reads it, so the TUI can say a cancel waits on a commit.
	running *atomic.Int64

	mu      sync.Mutex
	sealed  bool
	begun   int64
	calls   sync.WaitGroup
	pending []tool.CommitOutcome
}

// newTurnCommits returns the turnCommits of turn number turn, whose lines go to
// store (nil writes none). live counts its calls until their lines are queued and
// running counts them while they run; both are the App's and neither may be nil.
func newTurnCommits(store *session.Store, turn int, live, running *atomic.Int64) *turnCommits {
	return &turnCommits{store: store, turn: turn, live: live, running: running}
}

// withTurnCommits returns ctx carrying tc, for toolExecutor.Invoke to find.
func withTurnCommits(ctx context.Context, tc *turnCommits) context.Context {
	return context.WithValue(ctx, turnCommitsKey{}, tc)
}

// turnCommitsFrom returns the turnCommits ctx carries, or nil when it carries none.
func turnCommitsFrom(ctx context.Context) *turnCommits {
	tc, _ := ctx.Value(turnCommitsKey{}).(*turnCommits)
	return tc
}

// begin registers one git_commit call with the turn, before the call runs.
//
// It returns false, registering nothing, once finish has sealed the turn: the turn
// has ended, so the caller must not run the call (its context is done by then,
// since a call outlives its turn only when the turn was cancelled). Every call for
// which begin returned true must be followed by exactly one end. The check and the
// count share one lock with finish's seal, so no call can be registered while finish
// waits. Side effect: adds one to the App's live and running counts.
func (tc *turnCommits) begin() bool {
	if tc == nil {
		return true
	}
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if tc.sealed {
		return false
	}
	tc.calls.Add(1)
	tc.begun++
	tc.live.Add(1)
	tc.running.Add(1)
	return true
}

// end settles a call begin registered. made is the commit the call made, or nil
// when it made none (failed, refused, rejected, cancelled before the commit, or a
// shadow run). The outcome's file list is copied, so a later change by the tool
// cannot reach the queue. The line is not written here; drain or finish writes it.
// Side effect: takes the call off the App's running count (the live count waits for
// finish).
func (tc *turnCommits) end(made *tool.CommitOutcome) {
	if tc == nil {
		return
	}
	if made != nil {
		out := *made
		out.Files = slices.Clone(out.Files)
		tc.mu.Lock()
		tc.pending = append(tc.pending, out)
		tc.mu.Unlock()
	}
	tc.running.Add(-1)
	tc.calls.Done()
}

// drain writes the line of every commit queued so far, in the order the calls
// ended, and empties the queue. It must run on the turn's goroutine (the round
// point or finish). Lines go to the turn's store, and none is written when it is nil.
func (tc *turnCommits) drain() {
	if tc == nil {
		return
	}
	tc.mu.Lock()
	pending := tc.pending
	tc.pending = nil
	tc.mu.Unlock()
	if tc.store == nil {
		return
	}
	for _, p := range pending {
		tc.store.RecordCommit(tc.turn, p.ID, p.Subject, p.Files)
	}
}

// finish ends the turn for git_commit: it seals the turn so begin refuses any later
// call, waits for every call begin registered to end, and writes the lines still
// queued. RunTurn calls it once, after Agent.Turn returns on every path and before
// it records turn.completed, so each line lands after its call's tool.completed (the
// round was recorded before Turn returned, or, on an error path that records no
// result, there is no tool.completed to follow) and before turn.completed.
//
// The wait is bounded by the tool: a cancelled git_commit interrupts git, which is
// killed 5 seconds later, and its post-check and rollback each have a 10 second
// budget (design 3.6), about 35 seconds at worst (design 5.6). Side effect: takes the
// turn's calls off the App's live count once their lines are queued in the store.
//
// A second call is harmless: begun is taken and zeroed under the lock, so the calls
// are taken off the live count once (review 5d-f S1).
func (tc *turnCommits) finish() {
	if tc == nil {
		return
	}
	tc.mu.Lock()
	tc.sealed = true
	begun := tc.begun
	tc.begun = 0
	tc.mu.Unlock()
	tc.calls.Wait()
	tc.drain()
	tc.live.Add(-begun)
}

// commitRecorder is the agent.Recorder a turn's Agent writes through. RunTurn wraps
// the Agent's own Recorder (the session store) in it. It passes every record on
// unchanged and, after a message that holds tool results has been recorded, writes
// the commit lines queued by the calls of that round: the round point. The turn's
// other drain point is turnCommits.finish.
type commitRecorder struct {
	next    agent.Recorder
	commits *turnCommits
}

// Record implements agent.Recorder: it records m through the wrapped Recorder and,
// when m holds a tool result, drains the turn's queued commits right after it.
func (r *commitRecorder) Record(kind agent.RecordKind, m agent.Message) {
	// Looked at before the store gets the message, which it may keep or change.
	hasResult := slices.ContainsFunc(m.Content, func(b agent.Block) bool { return b.Kind == agent.BlockToolResult })
	r.next.Record(kind, m)
	if hasResult {
		r.commits.drain()
	}
}
