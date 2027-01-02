package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/cancelreader"

	"github.com/djm56/kirsch/internal/command"
)

// approvalReleaseHint is shown when the approval card is released.
const approvalReleaseHint = "approval pending — Tab to return to the card"

// Binding documents one key. The help overlay is built from this table, so the
// two cannot drift apart.
type Binding struct{ Key, Desc string }

// BindingGroup is one mode's bindings.
type BindingGroup struct {
	Mode     string
	Bindings []Binding
}

// bindingGroups is what the help overlay renders, mode by mode. ui-spec §5.2.
//
// It is the authority on what help *says*, not on what the program accepts.
// Some bound keys have no row here: the grid itself is pinned by screen 06 in
// plan/spec/kirsch-ui-screens.md, so adding a row is a spec amendment rather
// than a code change. Plan amendment 100 merged keys into existing rows: the
// Shift+Enter row also names Ctrl+J, the browsing PgUp/PgDn row also names
// j/k, and the g/G row also names End. Read a missing row as "not in the
// overlay", never as "not bound": the handlers in this file are what decide
// that.
//
// Quitting has no key row. A bare `q` used to quit from an empty composer and
// from the transcript; both are gone, because a key that ends the session on
// the first character of "query" is a key that ends it by accident. /quit and
// /exit are the ordinary way out, and they are listed in the commands column
// rather than here; the double Ctrl+C is the force quit (handleKey, ui-spec
// §5.3), and it has no row either.
var bindingGroups = []BindingGroup{
	{"composing", []Binding{
		{"Enter", "send"},
		{"Shift+Enter", "newline (or Ctrl+J)"},
		{"↑/↓", "history"},
		{"Shift+↑", "cards"},
		{"Tab", "complete /cmd · cards"},
		{"Esc", "cancel turn"},
		{"Ctrl+G", "bottom, re-pin"},
		{"PgUp/PgDn", "scroll"},
	}},
	{"browsing", []Binding{
		{"↑/↓", "select card/reply"},
		{"PgUp/PgDn j/k", "scroll"},
		{"Enter", "toggle preview"},
		{"d", "diff / content"},
		{"g/G End", "top / bottom, re-pin"},
		{"c", "copy reply"},
	}},
	{"approval", []Binding{
		{"y", "approve"},
		{"a", "+ session"},
		{"n", "reject"},
		{"d", "detail"},
	}},
	{"modal", []Binding{
		{"j/k ↑/↓", "scroll"},
		{"g/G", "top/bottom"},
		{"Esc", "close"},
	}},
}

// NormalizeInput builds the input reader for the Bubble Tea program, so that
// SS3-encoded Home and End reach it as the CSI forms it can decode.
//
// in is the process's standard input; ownership stays with the caller, because
// nothing here reads, writes or closes it. The return is the value to hand to
// tea.WithInput — or nil when in is nil or is not a terminal, and nil here means
// "install no input option at all", never "call tea.WithInput(nil)", which is
// Bubble Tea's idiom for disabling input entirely. Leaving the option off is
// what preserves Bubble Tea's own default path, which opens /dev/tty when stdin
// has been piped or redirected; tea.WithInput takes that fallback away, so a
// piped invocation wired through it draws a frame and then never sees a
// keystroke.
//
// Bubble Tea v1.3.10's key table carries `\x1b[1~`, `\x1b[H` and `\x1b[7~` for
// Home and `\x1b[4~`, `\x1b[F` and `\x1b[8~` for End, and it carries the SS3
// arrows `\x1bOA`–`\x1bOD`. It carries no `\x1bOH` and no `\x1bOF`. macOS
// Terminal's xterm-256color terminfo sets khome=\EOH and kend=\EOF, so on that
// terminal Home and End are exactly the two SS3 forms the table is missing —
// which is why the arrows work there and Home and End do not.
//
// An unmatched `\x1bOH` does not simply get dropped. Bubble Tea's fallback
// treats the ESC as an Alt prefix and the `O` as the key, so one Home keypress
// is delivered as two messages: alt+O, then a literal `H`. In the transcript
// pane both are no-ops; in the composer the stray rune is typed into the text.
// Rewriting the byte is what makes tea.KeyHome and tea.KeyEnd arrive at all, so
// the handlers keyed on them — and the textarea's own line-start and line-end
// bindings — start working without any of them changing.
//
// The rewrite is done on the bytes rather than by pairing the two messages back
// up in handleKey, because that pairing needs state on the Model, cannot tell a
// real alt+O followed by an H from a Home keypress, and would hold the latch
// open indefinitely between the two. Teaching Bubble Tea the two sequences
// instead is not on offer: its table is an unexported package variable built at
// init with no hook to extend it.
//
// The parameter is *os.File rather than io.Reader because Bubble Tea decides
// what a program's input can do by type-asserting it, so a wrapper that narrows
// the input to io.Reader silently takes two capabilities away:
//
//   - tty_unix.go asserts to term.File before calling term.MakeRaw. A
//     non-File input leaves the terminal canonical and echoing: keystrokes
//     arrive only on Enter, characters echo over the alt screen, and Ctrl+C
//     comes back as SIGINT rather than as a key.
//   - cancelreader.NewReader asserts to cancelreader.File, and the fallback it
//     returns otherwise has a Cancel that always reports failure, so every quit
//     and suspend burns Bubble Tea's full read-loop timeout with the read
//     goroutine still blocked.
//
// ss3File therefore embeds the file and overrides Read alone, and the two
// assertions beside it fail the build if that ever stops being true.
//
// Known gaps. Each degrades to the behaviour that was there before this
// function existed rather than to something worse, and the list is what has
// been found rather than a proof that nothing else is missing:
//   - A sequence split across two Read calls is not rewritten. Nothing is
//     buffered on purpose: holding a trailing ESC back to see what follows
//     would delay every bare Esc, and Esc cancels a turn, closes a modal and
//     leaves the transcript pane. A single keypress arrives in one read in
//     practice.
//   - The rewrite is not suppressed inside a bracketed paste, so a paste
//     containing the literal bytes ESC O H would have them altered. Pasting raw
//     escape bytes is already not meaningful input.
//   - A piped or redirected invocation is not covered at all, which is the
//     widest gap listed here. The nil above is what preserves Bubble Tea's own
//     fallback, and that fallback opens /dev/tty inside initInput, where nothing
//     can wrap it. So `kirsch < file` and `echo … | kirsch` do reach a real
//     terminal for input, and still deliver Home as alt+O plus a stray H —
//     exactly as every invocation did before this function existed. A gap in the
//     fix, not a regression from it, and easy to read as covered because the two
//     sentences above are about the same fallback working correctly.
//
// That last one is closable rather than blocked. NormalizeInput could open
// /dev/tty itself when stdin is not a terminal and return that wrapped, which is
// the same file Bubble Tea would otherwise have opened. The wrapper survives the
// trip: cancelreader's BSD path special-cases file.Name() == "/dev/tty" to avoid
// kqueue, and Name is promoted from the embedded *os.File, so that check still
// resolves through ss3File. What it costs is an owned descriptor to close and a
// second failure path on a startup that has none today, so it is left for a
// change that can carry both.
func NormalizeInput(in *os.File) io.Reader {
	if in == nil || !term.IsTerminal(in.Fd()) {
		return nil
	}
	return &ss3File{File: in}
}

// Bubble Tea reaches for both of these by type assertion, and an assertion that
// fails is silent — it selects a degraded path rather than returning an error.
// term.File gates raw mode; cancelreader.File gates cancellable reads. Asserting
// against the library's own interfaces rather than a local copy of their shape
// is deliberate: if a Bubble Tea upgrade widens either one, this stops compiling
// instead of quietly losing the capability again.
var (
	_ term.File         = (*ss3File)(nil)
	_ cancelreader.File = (*ss3File)(nil)
)

// ss3File is NormalizeInput's reader: the input file with Read overridden.
//
// The file is embedded rather than held in a named io.Reader field so that Fd,
// Name, Write and Close all reach the real descriptor. That is what keeps the
// value a term.File and a cancelreader.File — see NormalizeInput for what each
// of those gates — and it is also what keeps the rewrite on the read path under
// the kqueue cancel reader, which polls the descriptor it was handed but takes
// its bytes through this Read.
type ss3File struct{ *os.File }

// Read fills p from the input file and rewrites SS3 Home and End in place.
//
// It returns the file's own count and error unchanged: the rewrite never alters
// the length, so it cannot short-read or stall the caller. The n > 0 guard is
// there because p[:n] panics on a negative count, and a reader misbehaving
// upstream should not become a panic inside Bubble Tea's input goroutine.
func (s *ss3File) Read(p []byte) (int, error) {
	n, err := s.File.Read(p)
	if n > 0 {
		normalizeSS3(p[:n])
	}
	return n, err
}

// normalizeSS3 rewrites ESC O H into ESC [ H and ESC O F into ESC [ F in place.
//
// Only Home and End are touched. The SS3 arrows and SS3 F1–F4 are left alone
// because Bubble Tea already decodes those, and rewriting a sequence that
// already works is how a second bug gets introduced to fix the first.
func normalizeSS3(b []byte) {
	for i := 0; i+2 < len(b); i++ {
		if b[i] == 0x1b && b[i+1] == 'O' && (b[i+2] == 'H' || b[i+2] == 'F') {
			b[i+1] = '['
			i += 2 // step over the sequence just rewritten
		}
	}
}

// Messages driving time-based behaviour. Every one of them is an explicit
// message rather than a clock read, which is what keeps View() deterministic.
type (
	spinnerTickMsg  struct{}
	spinnerStartMsg struct{}
)

func tickSpinner() tea.Cmd {
	return tea.Tick(SpinnerFrame, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

// tickSpinnerOnce starts a tick chain only if one is not already running.
//
// Without the guard every ToolStartedMsg started a second chain alongside the
// one Init began, so the spinner ran at twice the rate after the first tool
// call and faster still after the next — and each chain kept a pending Cmd
// alive for the life of the program.
func (m *Model) tickSpinnerOnce() tea.Cmd {
	if m.spinnerAlive {
		return nil
	}
	m.spinnerAlive = true
	return tickSpinner()
}

// clearApprovalRelease clears the approval release flag and the approval hint if
// it is currently showing. If a different hint is displayed (e.g., "unknown
// command"), it is left unchanged.
func (m *Model) clearApprovalRelease() {
	m.approvalReleased = false
	if m.comp.Hint == approvalReleaseHint {
		m.setHint("", false)
	}
}

// Update is the single entry point for all state change. architecture.md §3
// rule 4: TUI state is mutated only here.
//
// While /new is pending, busy belongs to /new until update clears the pending
// flag, which it does in its NewSessionDoneMsg case. The cancelled turn can
// still send messages in that window, and many of their cases in update write
// m.busy. For example, TurnCompleteMsg and TurnErrorMsg clear it, and
// ToolCompletedMsg, ToolStartedMsg, CompactingMsg and an AssistantTextDeltaMsg
// that opens a new text block set a different verb. This wrapper holds busy
// against all of them: if /new was
// pending when the message arrived and is still pending after update has
// handled it, busy is put back to what it was on entry, whatever update wrote.
// A message after which /new is no longer pending is not held, so
// NewSessionDoneMsg ends busy. The rest of a held message's effect (cards,
// notices, token figures) is kept. Without this, a TurnCompleteMsg cleared
// busy, Enter reached Submit, and the app's "busy" refusal showed as a stray
// error card.
//
// /undo gets the same hold. While undoPending is set, busy belongs to the undo
// until its result, a refusal, a declined confirm or a bad-payload cancel ends it, and a late message
// from the cancelled turn cannot clear it. The two holds are independent: each is
// applied only to a message after which its own flag is still set.
//
// TurnCancelledMsg does not depend on the hold: update hands it to turnCancelled,
// which returns before its busy write while /new is pending.
//
// ManualCompactMsg also writes busy (it ends a compaction) and is held like
// the rest. It rarely arrives while /new is pending. /new typed into the
// composer goes through submit, keyComposing does not call submit while busy
// is active, and /compact sets busy when it starts, so a /new during a
// compaction needs busy cleared first. Esc does not clear it (cancelTurn
// returns early while compacting is set), but a message whose case in update
// clears busy can, if it is still in flight when /compact starts. Since busy
// belongs to the turn, the only such messages are the ending messages
// TurnCompleteMsg and TurnErrorMsg of a turn that was cancelled with Esc just
// before /compact, but Esc now keeps busy until that ending has arrived, so /compact
// cannot be typed before it. The flush ErrorMsg of ManualCompact's own
// flushStore (an ErrorMsg delivered by the app's outbox goroutine, independently
// of the Cmd that returns the ManualCompactMsg) no longer writes busy at all. A
// /new started in a gap leaves the ManualCompactMsg arriving while it is
// pending. Holding busy is then what /new needs; the message's other effects
// (compacting cleared, its notice) are kept.
//
// A cancelled turn (turnEnding, set by every Esc on a turn) gets the same hold,
// until the turn's ending message clears the flag: a late message of the
// cancelled turn must not clear busy and let a prompt be sent before the turn has
// ended (esc-stale-ending design).
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	if !m.newSessionPending && !m.undoPending && !m.turnEnding {
		return next, cmd
	}
	if nm, ok := next.(Model); ok {
		if (m.newSessionPending && nm.newSessionPending) || (m.undoPending && nm.undoPending) || (m.turnEnding && nm.turnEnding) {
			nm.busy = m.busy
			return nm, cmd
		}
	}
	return next, cmd
}

// update handles one message. Update wraps it; see there for the /new and /undo rule.
func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.relayout(m.layout())
		if m.modal != nil && m.modal.Kind == ModalPicker {
			// A resize changes the body height the picker draws, so the
			// stored offset may no longer show the selected row. Keys re-run
			// this, but the picker is on screen before the next one.
			m.keepSelectionInView(m.layout())
		}
		return m, nil

	case spinnerTickMsg:
		m.frame++
		return m, tickSpinner()

	case spinnerStartMsg:
		return m, m.tickSpinnerOnce()

	case WorkspaceInfoMsg:
		m.sess.Project, m.sess.Branch, m.sess.Dirty = msg.Project, msg.Branch, msg.Dirty
		m.projectTypes = msg.Types
		m.relayout(m.layout())
		return m, nil

	case ToolStartedMsg:
		// The name is the one the model's stream gave, before any tool checked it,
		// and the target comes from the model's input: each is sanitised as it is
		// stored, the store-time rule Sanitize's comment sets out.
		name := SanitizeSingleLine(msg.Name)
		id := m.appendBlock(Item{Kind: KindTool, Tool: &ToolCard{
			Name: name, Target: SanitizeSingleLine(msg.Target), State: StateRunning,
		}})
		m.toolCards[msg.ID] = id
		// Busy belongs to the turn, which sendUser made busy: a tool start only
		// relabels it. Invoke's fallback sends its own ToolStartedMsg from a goroutine
		// the agent does not wait for, so after a cancel it can arrive after the turn's
		// ending; setting busy then would leave it on with nothing left to clear it.
		if !m.busy.Active {
			m.relayout(m.layout())
			return m, nil
		}
		m.busy = Busy{Active: true, Verb: name}
		m.relayout(m.layout())
		return m, m.tickSpinnerOnce()

	case ToolTargetMsg:
		return m.applyToolTarget(msg)

	case ToolCompletedMsg:
		return m.applyToolResult(msg)

	case CompactingMsg:
		m.busy = Busy{Active: true, Verb: "compacting"}
		m.relayout(m.layout())
		return m, m.tickSpinnerOnce()

	case SessionCompactedMsg:
		m.sess.Compacted = true
		m.relayout(m.layout())
		return m, nil

	case ManualCompactMsg:
		// Ends the compaction: clears compacting and busy. busy may already
		// have been cleared by another message (see the Update docblock). The
		// app sends this message once, when compaction has finished, so it
		// carries the real outcome. Every outcome is a notice, never an error
		// card.
		m.compacting = false
		m.busy = Busy{}
		switch msg.Outcome {
		case ManualCompactApplied:
			m.sess.Compacted = true
			m.notice("compaction complete")
		case ManualCompactNothing:
			m.notice("nothing to compact yet")
		case ManualCompactCancelled:
			m.notice("compaction cancelled")
		case ManualCompactBusy:
			m.notice("cannot compact while a turn is running")
		case ManualCompactFailed:
			m.notice("compaction failed: " + SanitizeSingleLine(msg.Detail))
		default:
			m.notice("compaction failed: unrecognised outcome")
		}
		m.relayout(m.layout())
		return m, nil

	case NewSessionDoneMsg:
		return m.applyNewSessionDone(msg)

	case UndoPlanMsg:
		return m.applyUndoPlan(msg)

	case UndoResultMsg:
		return m.applyUndoResult(msg)

	case ErrorMsg:
		m.appendBlock(Item{Kind: KindError, Err: &ErrorCard{
			// Both are stored as single lines; each line of the source text is
			// cut at MaxRenderedLineWidth with a "⋯" (ui-spec §7.1). Message is
			// drawn through wrap, which strips no escapes or control characters
			// (view.go); Kind is a box title drawn by box, not through wrap
			// (cards.go), so it gets no cleaning later.
			Kind:    SanitizeSingleLine(msg.Kind),
			Message: SanitizeSingleLine(msg.Message),
			Hint:    "Enter to expand",
			Detail:  SanitizeLines(msg.Detail),
		}})
		// busy is left alone. The message is a flush failure reported by the app's
		// outbox after a turn's ending is queued, so it can reach a later turn, and
		// nothing relies on it to end busy: a manual compaction ends with its own
		// ManualCompactMsg and a turn with its ending message.
		m.relayout(m.layout())
		return m, nil

	case NoticeMsg:
		inserted := false
		if msg.BeforeTool != 0 {
			if card, ok := m.toolCards[msg.BeforeTool]; ok {
				inserted = m.insertBlockBefore(card, Item{Kind: KindNotice, Notice: &NoticeCard{Text: SanitizeSingleLine(msg.Text)}})
			}
		}
		if !inserted {
			m.notice(msg.Text)
		}
		m.relayout(m.layout())
		return m, nil

	case NudgeMsg:
		// A note on the reply just shown: text only, through the same helper as every
		// other notice. No state is kept, no key is bound, nothing is run.
		m.notice(nudgeText(msg))
		m.relayout(m.layout())
		return m, nil

	case DiffResultMsg:
		// Ignore stale diff results from earlier /diff invocations (W-B).
		if msg.Seq == m.pendingDiffSeq {
			m.applyDiffResult(msg.Result)
			m.scroll.repin()
			m.relayout(m.layout())
		}
		return m, nil

	case ModelDiscoveredMsg:
		// Ignore the answer to an earlier /model, or to one before /new.
		if msg.Seq == m.pendingModelSeq {
			m.applyModelDiscovery(msg.Result)
			m.relayout(m.layout())
		}
		return m, nil

	case CopyResultMsg:
		m.applyCopyResult(msg)
		return m, nil

	case TranscriptLoadedMsg:
		for i := range msg.Items {
			m.appendBlock(sanitiseToolHead(msg.Items[i]))
		}
		if msg.Recovered {
			m.status.Warnings = append(m.status.Warnings, "recovered session")
			m.notice("session recovered")
		}
		m.relayout(m.layout())
		return m, nil

	case ApprovalRequestedMsg:
		return m.receiveApprovalRequest(msg)

	case ApprovalResolvedMsg:
		return m.updateApprovalOutcome(msg), nil

	case OnboardingStateMsg:
		m.onboarding = &OnboardingState{
			NoAPIKey:           msg.NoAPIKey,
			KeyVars:            msg.KeyVars,
			NotGitRepo:         msg.NotGitRepo,
			UnknownModel:       msg.UnknownModel,
			Endpoint:           msg.Endpoint,
			ShowDataFlowNotice: msg.ShowDataFlowNotice,
		}
		m.relayout(m.layout())
		return m, nil

	case OnboardingClearMsg:
		m.onboarding = nil
		m.relayout(m.layout())
		return m, nil

	case StatusWarningMsg:
		m.status.Warnings = append(m.status.Warnings, msg.Text)
		m.relayout(m.layout())
		return m, nil

	case ActivityMsg:
		// A hook is running or has stopped (m85-d4).
		return m.applyActivity(msg)

	case ReadOnlyMsg:
		// A `block` hook put the process in read-only state (m85-d6, D7): one notice
		// per transcript. The status segment does not depend on this message.
		return m.applyReadOnly(msg)

	case ContextAddedMsg:
		// A session_start hook's context reached the model (m85-d5): a collapsed
		// card; the text is shown by /hooks, never by this event.
		return m.applyContextAdded(msg)

	case AssistantTextDeltaMsg:
		if id, ok := m.textBlocks[msg.BlockID]; ok {
			if m.tr.AppendText(id, msg.Delta) {
				m.relayout(m.layout())
			}
			return m, nil
		}
		id := m.appendBlock(Item{Kind: KindAssistant, Text: &TextBlock{
			Raw:       msg.Delta,
			Lines:     SanitizeLines(msg.Delta),
			Streaming: true,
		}})
		m.textBlocks[msg.BlockID] = id
		m.busy = Busy{Active: true, Verb: "thinking"}
		m.relayout(m.layout())
		return m, m.tickSpinnerOnce()

	case ThinkingDeltaMsg:
		if id, ok := m.thinkingBlocks[msg.BlockID]; ok {
			m.tr.AppendThinking(id, msg.Delta)
		} else {
			id := m.appendBlock(Item{Kind: KindThinking, Thinking: &ThinkingCard{
				Tokens: len(strings.Fields(msg.Delta)),
				Raw:    msg.Delta,
			}})
			m.thinkingBlocks[msg.BlockID] = id
		}
		m.relayout(m.layout())
		return m, nil

	case UsageMsg:
		m.status.Tokens = msg.InputTokens + msg.OutputTokens + msg.CacheReadTokens + msg.CacheWriteTokens
		m.relayout(m.layout())
		return m, nil

	case AgentChangedMsg:
		m.status.Agent = SanitizeSingleLine(msg.Name)
	case PatchLevelChangedMsg:
		m.status.Patches = SanitizeSingleLine(msg.Level)
		m.relayout(m.layout())
		return m, nil

	case ModelChangedMsg:
		m.status.Endpoint = msg.Endpoint
		// The model can be a discovered id, which is server text: it is neutralised
		// here, at the point it enters the status bar and /status.
		m.status.Model = SanitizeSingleLine(msg.Model)
		m.status.Family = deriveFamily(m.status.Model)
		m.status.ContextWindow = msg.ContextWindow
		m.status.EstimatedTokens = 0
		// The gauge is the old endpoint's; internal/app sends the new one's next.
		m.status.Quota = QuotaGauge{}
		m.relayout(m.layout())
		return m, nil

	case QuotaGaugeMsg:
		m.status.Quota = msg.Gauge
		m.status.Quota.Window = SanitizeSingleLine(msg.Gauge.Window)
		m.relayout(m.layout())
		return m, nil

	case SessionUsageMsg:
		m.status.SessionTokensIn = msg.TokensIn
		m.status.SessionTokensOut = msg.TokensOut
		m.status.SessionTokensCacheR = msg.CacheRead
		m.status.SessionTokensCacheW = msg.CacheWrite
		m.status.SessionCostUSD = msg.CostUSD
		m.status.SessionCostState = msg.CostState
		// ui-spec §7.5: a dim transcript notice, once per session. The flag is
		// reset by resetForNewSession, so a new session shows it again.
		if !msg.ModelKnown && !m.unknownModelNoticeShown {
			m.notice(unknownModelNotice)
			m.unknownModelNoticeShown = true
		}
		m.relayout(m.layout())
		return m, nil

	case BudgetMsg:
		m.status.EstimatedTokens = msg.EstimatedTokens
		m.status.ContextWindow = msg.ContextWindow
		m.relayout(m.layout())
		return m, nil

	case TurnCompleteMsg:
		for i := range m.tr.Items() {
			it := &m.tr.Items()[i]
			if it.Kind == KindAssistant && it.Text != nil && it.Text.Streaming {
				it.Text.Streaming = false
				it.Text.Source = it.Text.Raw // the copy path reads Source once the stream has ended
				it.Text.Raw = ""             // Lines holds the sanitised text; with Streaming false, AppendText refuses the block before it would read or seed Raw
			}
		}
		m.textBlocks = map[int64]ItemID{}
		m.thinkingBlocks = map[int64]ItemID{}
		m.busy = Busy{}
		m.turnEnding = false
		m.status.EstimatedTokens = 0
		m.relayout(m.layout())
		return m, nil

	case TurnErrorMsg:
		m.appendBlock(Item{Kind: KindError, Err: &ErrorCard{
			// Single lines, as in ErrorMsg above.
			Kind:    SanitizeSingleLine(msg.Kind),
			Message: SanitizeSingleLine(msg.Message),
			Hint:    "Enter to expand",
			Detail:  SanitizeLines(msg.Detail),
		}})
		for i := range m.tr.Items() {
			it := &m.tr.Items()[i]
			if it.Kind == KindAssistant && it.Text != nil && it.Text.Streaming {
				it.Text.Streaming = false
				it.Text.Source = it.Text.Raw // as in TurnCompleteMsg
				it.Text.Raw = ""
			}
		}
		m.textBlocks = map[int64]ItemID{}
		m.thinkingBlocks = map[int64]ItemID{}
		m.busy = Busy{}
		m.turnEnding = false
		m.status.EstimatedTokens = 0
		m.relayout(m.layout())
		return m, nil

	case TurnCancelledMsg:
		// The report that a turn ended cancelled. It never cancels anything itself:
		// it may arrive after another turn started, and calling Cancel then would
		// cancel that turn (review 5d-f W1).
		m = m.turnCancelled()
		m.textBlocks = map[int64]ItemID{}
		m.thinkingBlocks = map[int64]ItemID{}
		m.status.EstimatedTokens = 0
		return m, nil

	case CommandOutputChunkMsg:
		if id, ok := m.toolCards[msg.ID]; ok {
			m.tr.AppendCommandOutput(id, msg.Chunk)
			m.relayout(m.layout())
		}
		return m, nil

	case tea.KeyMsg:
		lay := m.layout()
		m.relayout(lay)
		return m.dispatchKey(msg, lay)
	}
	return m, nil
}

// dispatchKey runs one keypress and rebuilds the transcript cache when that
// keypress invalidated it.
//
// Update relayouts once, before the key is dispatched, against the layout the
// model had *before* the key. Three things a handler does can make that stale,
// and each leaves the frame View is about to draw disagreeing with the state the
// model reports:
//
//   - The overlay state changed. relayout flattens the transcript with a dimmed
//     palette while a modal or confirm is open, so a handler that opens or closes
//     one invalidates the very cache it is about to be drawn from. Closing an
//     overlay left the whole window dimmed with nothing drawn over it until the
//     next keypress rebuilt the cache, which reads as "Esc twice to get the
//     colours back"; opening one left the strip of transcript beside the box at
//     full brightness for exactly as long.
//   - The layout changed. The composer's height is part of the geometry — a line
//     added or removed, a hint row appearing or going away — and it sets where
//     the transcript's bottom edge falls. View computes the layout fresh, so a
//     handler that changes the composer's height and does not rebuild leaves the
//     pinned offset measured against a viewport that no longer exists: the model
//     still reports Pinned while the bottom line of the transcript sits below the
//     fold.
//   - The gutter moved. relayout draws the selection gutter beside whichever item
//     is m.sel or m.pendingApproval, and takes its two columns out of that item's
//     content width — so moving either one rewraps two cards and cannot be a
//     cache hit. The two halves of this check are not the same kind of thing. The
//     m.sel half fixes a live defect: keyComposing's Shift+↑ arm moves the selection
//     through setBase, which does not relayout, and neither does the
//     revealSelection call beside it — so entering Browsing drew a frame with no
//     gutter until some later keypress happened to rebuild.
//     TestEnteringBrowsingDrawsTheGutterInTheSameFrame pins exactly that, and
//     removing this half of the check fails it. The m.pendingApproval half is
//     genuine belt-and-braces: every path that moves it today relayouts behind
//     the call, so removing that half alone breaks nothing. It is here because it
//     is the identical shape, and the next handler to move it is the one that
//     will forget.
//
// All three checks live here rather than at the handlers that trip them, and all
// three key off exactly what relayout and View consume, so a path added later
// cannot reintroduce any of the defects by forgetting. A handler is still free to
// relayout for its own reasons; doing so simply makes the comparison below find
// nothing to do.
func (m Model) dispatchKey(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	before := m.overlayOpen()
	next, cmd := m.handleKey(k, lay)
	// Every handler returns a Model by construction; the comma-ok form degrades
	// to the un-rebuilt frame rather than panicking inside the render loop if
	// that ever stops being true.
	nm, ok := next.(Model)
	if !ok {
		return next, cmd
	}
	// Layout is a plain value of ints and bools, so == compares the whole
	// geometry rather than the composer height alone.
	after := nm.layout()
	if nm.overlayOpen() == before && after == lay &&
		nm.sel == m.sel && nm.pendingApproval == m.pendingApproval {
		return next, cmd
	}
	nm.relayout(after)
	return nm, cmd
}

// sanitiseToolHead returns it with a tool card's Name, Target, Summary and Note
// sanitised as single lines, as the cards a live call makes are sanitised when they
// are stored. A resumed session's cards arrive built by internal/app's
// transcriptToItems, which fills Name and Target from the tool calls the model sent
// in an earlier session; Summary and Note are sanitised too, though that builder
// leaves them empty, so whatever builds a card later gets the same treatment. The
// head also draws the truncation glyph when Trunc is non-empty, but Trunc's own text
// is never drawn, so it is not sanitised here: Trunc is set to fixed text by
// applyToolResult and by loadFixture (fake.go). The card is copied, so the message's own
// item is left as it came. An item that is not a tool card is returned unchanged.
func sanitiseToolHead(it Item) Item {
	if it.Kind != KindTool || it.Tool == nil {
		return it
	}
	c := *it.Tool
	c.Name, c.Target, c.Summary = SanitizeSingleLine(c.Name), SanitizeSingleLine(c.Target), SanitizeSingleLine(c.Summary)
	c.Note = SanitizeSingleLine(c.Note)
	it.Tool = &c
	return it
}

// applyToolTarget gives a running card the target of its complete call, sanitised
// as it is stored. The card is found through toolCards; an unknown ID, a target
// that is empty once sanitised, or a card that has left the running state changes
// nothing. The head's width follows the target, so the layout is worked out again.
func (m Model) applyToolTarget(msg ToolTargetMsg) (tea.Model, tea.Cmd) {
	cardID, known := m.toolCards[msg.ID]
	target := SanitizeSingleLine(msg.Target)
	if !known || target == "" {
		return m, nil
	}
	if m.tr.MutateTool(cardID, func(c *ToolCard) { c.Target = target }) {
		m.relayout(m.layout())
	}
	return m, nil
}

// applyToolResult folds a finished tool into its running card.
//
// The card is mutated in place through the transcript's terminal-state guard
// rather than appended fresh, so the running card the user is already looking
// at becomes the completed one — ui-spec §3.8's rule that a card is never
// rewritten once *terminal* is about final states, not about this transition.
func (m Model) applyToolResult(msg ToolCompletedMsg) (tea.Model, tea.Cmd) {
	// The name, the target and the summary are drawn on the card's one-row head
	// and can carry model-supplied text (a failed read_file's message names the
	// path it was given), so they are sanitised as they are stored.
	target := SanitizeSingleLine(msg.Target)
	cardID, known := m.toolCards[msg.ID]
	if !known {
		cardID = m.appendBlock(Item{Kind: KindTool, Tool: &ToolCard{
			Name: SanitizeSingleLine(msg.Name), Target: target, State: StateRunning,
		}})
	}
	delete(m.toolCards, msg.ID)
	// A result for a card the turn still had running relabels busy below; a late
	// result for one that Esc or an ending already settled does not.
	wasRunning := false
	if it, _, ok := m.tr.Find(cardID); ok && it.Tool != nil {
		wasRunning = it.Tool.State == StateRunning
	}

	m.tr.MutateTool(cardID, func(c *ToolCard) {
		c.Elapsed = msg.Elapsed
		// The result carries the target too, so a card is right when no
		// ToolTargetMsg arrived before it.
		if target != "" {
			c.Target = target
		}
		out := trimTrailingEmpty(SanitizeLines(msg.Content), msg.Content)
		// If the trimmed result is a single empty string, store nil so the box doesn't render
		if len(out) == 1 && out[0] == "" {
			c.Out = nil
		} else {
			c.Out = out
		}
		switch {
		case msg.OK:
			c.State = StateOK
			c.Summary = SanitizeSingleLine(msg.Summary)
		case msg.ErrorKind == "cancelled":
			c.State = StateCancelled
			c.Summary = SanitizeSingleLine(msg.ErrorMsg)
		default:
			c.State = StateError
			c.Summary = SanitizeSingleLine(msg.ErrorMsg)
		}
		if msg.Truncated {
			c.Trunc = "truncated"
		}
	})

	// A workspace violation is a tool error the model could handle, so it stays
	// a tool card with ✗ rather than being promoted to a red error card.
	// architecture.md §8; ui-spec §3.6.
	//
	// Busy belongs to the turn, from sendUser to its ending message, so a tool
	// result never clears it: the model is working again, hence "thinking". An
	// idle model stays idle and a held one (turnEnding) keeps its label, so a late
	// result from a cancelled turn cannot touch the next turn's busy state.
	if wasRunning && m.busy.Active && !m.turnEnding {
		m.busy = Busy{Active: true, Verb: "thinking"}
	}
	m.sel = cardID
	m.relayout(m.layout())
	return m, nil
}

// receiveApprovalRequest handles an incoming approval request from the tool
// goroutine. It adds an approval card to the transcript and sets the pending
// approval state, allowing the user to respond with y/a/n keys.
func (m Model) receiveApprovalRequest(msg ApprovalRequestedMsg) (tea.Model, tea.Cmd) {
	// Create an approval card from the message.
	// Kind is mapped from the msg.Kind string.
	// GrantScope is set to indicate whether [a] should appear (OffersSessionGrant
	// checks Kind==ApprovalCommand && GrantScope!="").
	// Subject and Detail come from the message, computed by app.
	// All text fields are sanitised at ingestion to strip ANSI escape sequences
	// and other control characters, protecting against malicious content in paths
	// and diff lines.
	// Architecture.md §3 rule 4: TUI state is mutated only inside Update.

	kind := ApprovalPatch // default
	switch msg.Kind {
	case "command":
		kind = ApprovalCommand
	case ApprovalKindLoop:
		kind = ApprovalLoop
	case ApprovalKindCommit:
		kind = ApprovalCommit // no grant scope: grantScope below is set for commands only
	}

	// GrantScope holds the argv prefix for display; it's non-empty iff [a] is offered.
	// For patches, GrantScope must be empty even if CanApproveForSession is true.
	// Single-row fields must not contain newlines, which would break the box rendering.
	grantScope := ""
	if msg.CanApproveForSession && kind == ApprovalCommand {
		grantScope = SanitizeSingleLine(msg.GrantScope)
	}

	// Sanitise each Detail line individually to preserve line structure,
	// splitting any embedded newlines into separate elements.
	sanitizedDetail := sanitizeAndSplitLines(strings.Join(msg.Detail, "\n"))

	// Sanitise each Diff line individually to preserve line structure,
	// splitting any embedded newlines into separate elements.
	sanitizedDiff := sanitizeAndSplitLines(strings.Join(msg.DiffLines, "\n"))

	cardID := m.appendBlock(Item{
		Kind: KindApproval,
		Approval: &ApprovalCard{
			Kind:         kind,
			Title:        SanitizeSingleLine(msg.Description),
			Subject:      SanitizeSingleLine(msg.Subject),
			Detail:       sanitizedDetail,
			GrantScope:   grantScope,
			Outcome:      Unresolved,
			RequestedAt:  m.now(),
			DiffFilename: SanitizeSingleLine(msg.DiffFilename),
			Diff:         sanitizedDiff,
			Added:        msg.DiffAdded,
			Removed:      msg.DiffRemoved,
			ToolItem:     0, // Will be set below if linked to a tool
		},
	})

	// Link the approval to its tool if ToolID is set and the tool exists.
	// Linking must be all-or-nothing: only set the approval's ToolItem if
	// MutateTool succeeds in setting the tool's ApprovalItem.
	if msg.ToolID != 0 {
		if toolItemID, ok := m.toolCards[msg.ToolID]; ok {
			// Set the tool's ApprovalItem reference via the mutation helper.
			// MutateTool returns false if the tool is in a terminal state.
			if m.tr.MutateTool(toolItemID, func(tc *ToolCard) {
				tc.ApprovalItem = cardID
			}) {
				// Only set the approval's ToolItem if the tool was successfully mutated.
				if it, _, found := m.tr.Find(cardID); found && it.Kind == KindApproval {
					it.Approval.ToolItem = toolItemID
				}
			}
		}
	}

	m.pendingApproval = cardID
	m.pendingApprovalID = msg.ID
	m.clearApprovalRelease()
	m.setHint("", false) // an arriving approval card clears any hint, a copy notice included
	m.approvalCards[msg.ID] = cardID

	m.relayout(m.layout())
	return m, nil
}

// layout resolves this model's frame geometry. It is the only place the overlay
// flag is supplied, so View and every handler read the same region height.
func (m Model) layout() Layout {
	return computeLayout(m.width, m.height, m.comp.contentLines(), m.overlayOpen())
}

// handleKey dispatches to exactly one mode handler.
//
// There is no fallback arm. Pre-passes run first, and a pre-pass that handles a
// key returns before the mode switch; a key that gets past them reaches exactly
// one mode handler, so a key cannot be handled twice. In particular a
// tea.KeyMsg reaches the textarea through exactly one call — ta.Update at the
// foot of keyComposing, the only ta.Update in the package — which is what stops
// every other mode from leaking keystrokes into the composer. ui-spec §5.2.
//
// That is narrower than "the textarea is only written from keyComposing", and
// deliberately so: handlePaste and applyConfirm's ConfirmLargePaste arm both
// write it through InsertString from outside. They carry literal text, never
// keys, so they leave the rule above intact.
func (m Model) handleKey(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	// Bracketed paste is literal text, never keys. ui-spec §7.2. On Bubble Tea
	// v1 it arrives as a KeyMsg with Paste set; there is no tea.PasteMsg.
	if k.Paste {
		return m.handlePaste(string(k.Runes))
	}

	// The only key allowed to bypass mode dispatch: the double-Ctrl+C force
	// quit, which fires from any mode. A *single* Ctrl+C does not bypass —
	// its meaning is per-mode, so it falls through. ui-spec §5.3.
	if k.Type == tea.KeyCtrlC {
		now := m.now()
		if !m.lastCtrlC.IsZero() && now.Sub(m.lastCtrlC) < DoubleInterrupt {
			return m.quitWith(QuitCancel)
		}
		m.lastCtrlC = now
	}

	switch m.mode() {
	case ModeModal:
		return m.keyModal(k, lay)
	case ModeApprovalPending:
		return m.keyApproval(k, lay)
	case ModeConfirm:
		return m.keyConfirm(k, lay)
	case ModeBrowsing:
		return m.keyBrowsing(k, lay)
	default:
		return m.keyComposing(k, lay)
	}
}

func (m Model) keyComposing(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	switch k.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		if m.busy.Active {
			return m.cancelTurn(), nil
		}
		m.comp.Reset()
		return m, nil

	case tea.KeyEnter:
		// ESC+CR arrives here as Alt=true. Terminals send it for Shift+Enter,
		// for Alt+Enter, or for neither — which one a given terminal produces
		// is not something Kirsch gets to decide, so it accepts the sequence
		// rather than the key name. Ctrl+J below is the always-representable
		// route. ui-spec §5.2, plan amendments 29 and 40.
		if k.Alt {
			m.comp.ta.InsertString("\n")
			return m, nil
		}
		if m.busy.Active {
			return m, nil
		}
		return m.submit(lay)

	case tea.KeyCtrlJ:
		m.comp.ta.InsertString("\n")
		return m, nil

	case tea.KeyTab:
		value := m.comp.Value()
		// Check if this is a slash command with no whitespace yet (name-only).
		if strings.HasPrefix(value, "/") && !strings.ContainsAny(value, " \t\n") {
			// Try to complete a unique prefix.
			cmd := strings.TrimPrefix(value, "/")
			if full, unique := completeSlashIn(m.builtinNames(), cmd, m.custom...); unique {
				m.comp.SetValue("/" + full)
				return m, nil
			}
			// Ambiguous or no match: stay in Composing
			return m, nil
		}
		// Otherwise, Tab moves to Browsing (like Shift+↑)
		m.setBase(BaseBrowsing)
		m.revealSelection(lay.TranscriptH)
		return m, nil

	case tea.KeyCtrlG:
		// The way back to the bottom without leaving the composer and without
		// sending anything. Before this, every re-pin reachable from Composing
		// put something in the transcript first — sending a message, or
		// submitting a slash command — so a reader who scrolled up and then
		// decided not to send after all had no single key that returned the
		// view. ↑ then End did it in two, by way of a mode they did not want.
		//
		// Ctrl+G rather than End or Ctrl+End. All three spell "go to the
		// bottom"; the other two are already spoken for here, because bubbles
		// v1.0.0 binds End to LineEnd and Ctrl+End to InputEnd (textarea.go:88
		// and :91). Taking either would buy a scroll at the price of a cursor
		// movement in a composer that can be several lines tall. Ctrl+G is also
		// the sturdiest of the three on the wire: it is BEL, a single C0 byte,
		// where Ctrl+End is a modified-key escape sequence. This package already
		// carries evidence that the plain forms of those keys are not decoded
		// everywhere — normalizeSS3 above exists because macOS Terminal sends
		// bare Home and End as SS3, which Bubble Tea v1.3.10 does not read. That
		// is about the unmodified keys, so it does not by itself prove anything
		// about Ctrl+End; what it establishes is that this family of keys is
		// where terminal disagreement actually lands, and a single control byte
		// sidesteps the question. Bare `G` was never a candidate: it has to stay
		// an ordinary character while typing, and
		// TestGAndCapitalGAreLiteralInTheComposer holds that line.
		//
		// repin() sets the pin and no offset — relayout derives the offset from
		// the pin — so the two are called together, in this order, exactly as
		// both Browsing arms do it. Split them and the model reports itself
		// pinned while the frame still shows the old position.
		//
		// Deliberately ahead of the busy guard below: this moves the viewport
		// rather than entering text, and a live turn streaming into the
		// transcript is when getting back to the bottom is worth the most.
		//
		// ui-spec §2.4 and §5.2's composing table both list this key (plan
		// amendment 100 added the help row).
		m.scroll.repin() // re-pin: Ctrl+G is "go to the bottom" from the composer
		m.relayout(lay)
		return m, nil

	case tea.KeyPgUp, tea.KeyPgDown:
		// Scrolls the transcript a page from the composer, exactly as Browsing's
		// PgUp/PgDn do (same page size, same setOffset), and likewise ahead of the
		// busy guard below so it works while a turn is live. It touches only the
		// viewport: the mode, the composer's text and hint, and the card
		// selection stay as they are, which is why it returns here and never
		// reaches the textarea. Scrolling to the bottom re-pins and clears the
		// "↓ N new" count inside setOffset. ui-spec §2.4, §5.2.
		page := maxInt(1, lay.TranscriptH-1)
		if k.Type == tea.KeyPgUp {
			page = -page
		}
		m.scroll.setOffset(m.scroll.Offset+page, len(m.lines), lay.TranscriptH)
		return m, nil

	case tea.KeyShiftUp:
		// Shift+↑ enters Browsing (the old ↑ behavior)
		m.setBase(BaseBrowsing)
		m.revealSelection(lay.TranscriptH)
		return m, nil

	case tea.KeyUp:
		if !m.busy.Active && m.comp.ta.Line() == 0 && m.comp.ta.LineInfo().RowOffset == 0 {
			// At logical line 0, first visual row, and not busy: try history
			if m.comp.historyUp() {
				return m, nil
			}
			// History did nothing, let the textarea handle it (move cursor up)
		}

	case tea.KeyDown:
		// LineCount() is 1-indexed (minimum 1), Line() is 0-indexed
		li := m.comp.ta.LineInfo()
		if !m.busy.Active && m.comp.ta.Line() == m.comp.ta.LineCount()-1 && li.RowOffset == li.Height-1 {
			// At logical last line, last visual row, and not busy: try history
			if m.comp.historyDown() {
				return m, nil
			}
			// History did nothing, let the textarea handle it (move cursor down)
		}
	}

	if m.busy.Active {
		return m, nil // composer is input-disabled while a turn is live, §2
	}

	// Everything else reaches the textarea — including `?`, which is a literal
	// character here and NOT the help key. A help overlay that fires mid-
	// sentence makes the composer unusable. ui-spec §5.1.
	var cmd tea.Cmd
	m.comp.ta, cmd = m.comp.ta.Update(k)
	m.setHint("", false) // any key that reaches the text area clears the hint, a copy notice included
	return m, cmd
}

func (m Model) keyBrowsing(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	switch k.Type {
	case tea.KeyEsc, tea.KeyTab:
		// Esc and Tab both hand focus back to the composer through setBase and
		// do nothing else, so neither touches the scroll state: setBase sets the
		// base mode, the composer's focus and, when nothing is selected, the
		// selection. ui-spec §2.4 says Esc does not re-pin, and §5.2's Browsing
		// table says the same of `Tab` / `Esc`; the keys and actions that do
		// re-pin are listed in §2.4.
		m.setBase(BaseComposing)
		return m, nil

	case tea.KeyUp:
		if id, ok := m.tr.nextSelectable(m.sel, -1); ok {
			m.sel = id
			m.relayout(lay)
			m.revealSelection(lay.TranscriptH)
		}
		return m, nil

	case tea.KeyDown:
		if id, ok := m.tr.nextSelectable(m.sel, +1); ok {
			m.sel = id
			m.relayout(lay)
			m.revealSelection(lay.TranscriptH)
			return m, nil
		}
		m.setBase(BaseComposing) // past the last selectable item: focus returns to the composer
		return m, nil

	case tea.KeyPgUp:
		// Scrolls without moving the selection. ui-spec §2.4.
		m.scroll.setOffset(m.scroll.Offset-maxInt(1, lay.TranscriptH-1), len(m.lines), lay.TranscriptH)
		return m, nil

	case tea.KeyPgDown:
		m.scroll.setOffset(m.scroll.Offset+maxInt(1, lay.TranscriptH-1), len(m.lines), lay.TranscriptH)
		return m, nil

	case tea.KeyHome:
		m.scroll.setOffset(0, len(m.lines), lay.TranscriptH)
		return m, nil

	case tea.KeyEnd:
		m.scroll.repin() // re-pin: End returns to the bottom
		m.relayout(lay)
		return m, nil

	// Enter acts on the selected card and then scrolls the minimum distance to
	// keep it in view. A tool card toggles between its preview and its head
	// line; any other card toggles expanded. A reply or a user message has
	// nothing to expand, so Enter on one returns before any of that: no toggle,
	// no relayout, no scroll, and the pin is left as it was. ui-spec §5.2.
	case tea.KeyEnter:
		if m.sel == 0 {
			return m, nil
		}
		it, _, ok := m.tr.Find(m.sel)
		if !ok || it.Kind == KindAssistant || it.Kind == KindUser {
			return m, nil
		}
		if it.Kind == KindTool {
			// collapsed false is the preview, true is the head line only.
			m.collapsed[m.sel] = !m.collapsed[m.sel]
			m.relayout(lay)
			// Collapsing shortens the transcript, so clamp the offset to the new
			// maximum; otherwise blank rows pad the pane while unpinned.
			if !m.scroll.Pinned {
				m.scroll.setOffset(m.scroll.Offset, len(m.lines), lay.TranscriptH)
			}
		} else {
			m.expanded[m.sel] = !m.expanded[m.sel]
			m.relayout(lay)
		}
		m.revealSelection(lay.TranscriptH)
		return m, nil

	case tea.KeyCtrlC:
		return m, nil
	}

	switch string(k.Runes) {
	case "d":
		return m.openDetail(lay), nil

	// c copies the selected reply. It is a Browsing key only: in ApprovalPending
	// it is an ordinary key that releases the card. It never scrolls or re-pins.
	case "c":
		return m.copySelected()

	// j/k scroll one row without moving the selection and stop at the top and
	// bottom (setOffset clamps); j reaching the bottom re-pins, as PgDn does.
	case "j":
		m.scroll.setOffset(m.scroll.Offset+1, len(m.lines), lay.TranscriptH)
		return m, nil
	case "k":
		m.scroll.setOffset(m.scroll.Offset-1, len(m.lines), lay.TranscriptH)
		return m, nil

	// g/G mirror the modal's own g/G rather than inventing a second vocabulary
	// for the same gesture, and they are the keyboard-reachable form of Home and
	// End: on macOS Terminal those two arrive as SS3, which Bubble Tea v1.3.10
	// does not decode — see normalizeSS3. The help overlay lists them on the
	// `g/G End` row of the browsing block (screen 06, plan amendment 100).
	case "g":
		m.scroll.setOffset(0, len(m.lines), lay.TranscriptH)
		return m, nil
	case "G":
		m.scroll.repin() // re-pin: G is "go to the bottom", the same intent as End
		m.relayout(lay)
		return m, nil

	case "?":
		m.openModal(ModalState{Kind: ModalHelp, Title: "help", Lines: helpLinesFor(m.builtinNames(), m.custom...)})
		return m, nil
	}
	return m, nil
}

// keyApproval handles keys while an approval card is pending.
//
// Esc and Ctrl+C cancel the turn, whether the card is armed or released.
// Tab and Shift+↑ re-arm a released card; on an armed card they do nothing.
// ? and d act in both armed and released states.
// y, a, and n act only when armed. a acts only on a card that offers a session grant.
// Every other key that is not a navigation key releases the card. That includes
// control keys such as Ctrl+J. Navigation keys (Up, Down, Left, Right, PgUp, PgDown,
// Home, End) never release the card. Bracketed paste is dropped earlier by handlePaste
// and never reaches this function.
func (m Model) keyApproval(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	// Esc/Ctrl+C cancels the turn; the approval is not approved.
	// This resolves as Cancelled rather than Rejected to distinguish
	// from the user explicitly pressing 'n' to deny. Works armed or released.
	if k.Type == tea.KeyEsc || k.Type == tea.KeyCtrlC {
		return m.resolveApproval(Cancelled, lay), nil
	}

	// Tab or Shift+↑: if released, re-arm. If not released, do nothing.
	if k.Type == tea.KeyTab || k.Type == tea.KeyShiftUp {
		if m.approvalReleased {
			m.clearApprovalRelease()
		}
		return m, nil
	}

	// Help: show help modal, armed or released.
	if string(k.Runes) == "?" {
		m.openModal(ModalState{Kind: ModalHelp, Title: "help", Lines: helpLinesFor(m.builtinNames(), m.custom...)})
		return m, nil
	}

	// Detail: open detail modal, armed or released.
	if string(k.Runes) == "d" {
		m.sel = m.pendingApproval
		return m.openDetail(lay), nil
	}

	// y/a/n: act only when not released. When released, do nothing.
	if !m.approvalReleased {
		switch string(k.Runes) {
		case "y":
			return m.resolveApproval(Approved, lay), nil
		case "a":
			// Inert unless the card offers a grant. Enforced here and not only in
			// the renderer — otherwise a keyboard user could grant a patch. ADR 0006.
			if it, _, ok := m.tr.Find(m.pendingApproval); ok && it.Approval.OffersSessionGrant() {
				return m.resolveApproval(ApprovedSession, lay), nil
			}
			return m, nil
		case "n":
			return m.resolveApproval(Rejected, lay), nil
		}
	}

	// Any non-navigation key releases the card if it is not already released.
	isNavigation := isNavigationKey(k)
	if !isNavigation {
		// This is a typed key. Release the card if not already released.
		m.approvalReleased = true
		m.setHint(approvalReleaseHint, false)
	}

	return m, nil
}

// isNavigationKey reports whether k is a navigation key that should not release
// the approval card. Exactly eight keys: Up, Down, Left, Right, PgUp, PgDown, Home, End.
func isNavigationKey(k tea.KeyMsg) bool {
	switch k.Type {
	case tea.KeyUp, tea.KeyDown, tea.KeyLeft, tea.KeyRight,
		tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
		return true
	}
	return false
}

func (m Model) keyConfirm(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	if k.Type == tea.KeyEsc {
		return m.declineConfirm(), nil
	}
	switch string(k.Runes) {
	case "y":
		c := m.confirm
		m.confirm = nil
		m, cmd := m.applyConfirm(c, lay)
		return m, cmd
	case "n":
		return m.declineConfirm(), nil
	}
	return m, nil
}

// declineConfirm closes the confirm prompt without carrying it out. A declined
// /undo also ends the undo: busy is cleared and the user is told nothing changed.
func (m Model) declineConfirm() Model {
	c := m.confirm
	m.confirm = nil
	if c != nil && c.Action == ConfirmUndo {
		m.endUndo()
		m.notice("undo cancelled")
		m.relayout(m.layout())
	}
	return m
}

// endUndo clears the state /undo holds from the command to its result. It clears
// busy only while busy is still the "undoing" state /undo set, so it never wipes
// the busy state of something else.
func (m *Model) endUndo() {
	m.undoPending = false
	if m.busy.Active && m.busy.Verb == "undoing" {
		m.busy = Busy{}
	}
}

// undoFileListMax is how many paths the /undo confirm notice lists before "and N
// more" (design note 4.1).
const undoFileListMax = 8

// applyUndoPlan handles the answer of the UndoPlan callback. A refusal becomes a
// notice and ends the undo. A plan becomes a notice listing the files and a
// confirm prompt; busy and undoPending stay set while the prompt is open, so the
// composer is disabled and /new cannot run. A plan with no /undo in flight is
// stale and is dropped: nothing was changed, so nothing needs telling.
func (m Model) applyUndoPlan(msg UndoPlanMsg) (tea.Model, tea.Cmd) {
	if !m.undoPending {
		return m, nil
	}
	if msg.Refusal != "" {
		m.endUndo()
		m.notice(msg.Refusal)
		m.relayout(m.layout())
		return m, nil
	}
	n := len(msg.Files)
	files := make([]string, 0, undoFileListMax)
	for i, f := range msg.Files {
		if i == undoFileListMax {
			break
		}
		files = append(files, SanitizeSingleLine(f))
	}
	list := strings.Join(files, ", ")
	if n > undoFileListMax {
		list += " and " + itoa(n-undoFileListMax) + " more"
	}
	m.notice("the last patch changed " + countFiles(n) + ": " + list)
	m.askConfirm(ConfirmState{
		Prompt:  "Undo the last patch (" + countFiles(n) + ")?",
		Action:  ConfirmUndo,
		Payload: itoa(msg.Seq),
		Session: msg.Session,
	})
	m.scroll.repin() // re-pin: the list is the thing the prompt is about
	m.relayout(m.layout())
	return m, nil
}

// countFiles words a file count: "1 file", "3 files".
func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return itoa(n) + " files"
}

// applyUndoResult handles the answer of the Undo callback and ends the undo. It
// always shows the outcome, also when no /undo is thought to be in flight: the
// callback may have restored files, and the user must be told.
func (m Model) applyUndoResult(msg UndoResultMsg) (tea.Model, tea.Cmd) {
	m.endUndo()
	if msg.Refusal != "" {
		m.notice(msg.Refusal)
	} else {
		files := make([]string, 0, undoFileListMax)
		for i, f := range msg.Files {
			if i == undoFileListMax {
				break
			}
			files = append(files, SanitizeSingleLine(f))
		}
		text := "undid the last patch: restored " + countFiles(msg.Restored)
		if len(files) > 0 {
			text += ": " + strings.Join(files, ", ")
			if len(msg.Files) > undoFileListMax {
				text += " and " + itoa(len(msg.Files)-undoFileListMax) + " more"
			}
		}
		text += "; the model has not been told"
		if msg.Note != "" {
			text += ". " + msg.Note
		}
		m.notice(text)
	}
	m.scroll.repin()
	m.relayout(m.layout())
	return m, nil
}

// keyModal handles a key in the open modal. A picker's key goes to keyPicker;
// any other modal scrolls. ui-spec §4.
//
// Home and End sit alongside g/G rather than being left to them. The pair used
// to be unreachable on macOS Terminal, where both arrive as SS3 — which is why
// g/G exist at all — and NormalizeInput now delivers them as tea.KeyHome and
// tea.KeyEnd everywhere. A key that works in the transcript and does nothing in
// a modal reads as a broken modal, not as a deliberate omission.
//
// The offset counts display rows, and its range comes from modalExtent, which
// reads the same modalSizing the render draws from. PgUp and PgDn step by the body
// height modalExtent reports, the rows the box draws, with a floor of one row so
// the key still moves where the ladder draws no body. The step is not taken from
// lay.TranscriptH: that differs from the body height by the box's chrome, which is
// three or four rows depending on the rung modalFrameFor picks. Every scrolling
// key clamps the stored offset to [0, max(0, totalRows-bodyH)], takes its step,
// and clamps again.
// The first clamp matters after a resize, which leaves the stored offset alone and
// so can leave it past a range that has shrunk: a step taken from there would move
// nothing on screen and the press would be lost. The help overlay shares this
// handler, so it gets the same clamps; its lines never wrap, so its rows are its
// lines.
func (m Model) keyModal(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	if m.modal.Kind == ModalPicker {
		return m.keyPicker(k, lay)
	}
	_, bodyH := m.modalExtent(lay)
	page := maxInt(1, bodyH)
	// scroll moves the offset: clamp, step, clamp. to receives the clamped offset
	// and the last offset of the range, which is the top of the last page.
	scroll := func(to func(off, last int) int) {
		total, bodyH := m.modalExtent(lay)
		last := maxInt(0, total-bodyH)
		m.modal.Off = clamp(to(clamp(m.modal.Off, 0, last), last), 0, last)
	}
	up := func(n int) func(off, last int) int { return func(off, _ int) int { return off - n } }
	down := func(n int) func(off, last int) int { return func(off, _ int) int { return off + n } }
	top := func(_, _ int) int { return 0 }
	bottom := func(_, last int) int { return last }

	switch k.Type {
	case tea.KeyHome:
		scroll(top)
		return m, nil
	case tea.KeyEnd:
		scroll(bottom)
		return m, nil
	case tea.KeyEsc, tea.KeyCtrlC:
		// Returns to the *previous* mode, which the derivation supplies for
		// free: close the modal and mode() re-evaluates. From an approval that
		// means back to the pending approval, not the composer. ui-spec §4.
		m.closeModal()
		return m, nil
	case tea.KeyUp:
		scroll(up(1))
		return m, nil
	case tea.KeyDown:
		scroll(down(1))
		return m, nil
	case tea.KeyPgUp:
		scroll(up(page))
		return m, nil
	case tea.KeyPgDown:
		scroll(down(page))
		return m, nil
	}
	switch string(k.Runes) {
	case "k":
		scroll(up(1))
	case "j":
		scroll(down(1))
	case "g":
		scroll(top)
	case "G":
		scroll(bottom)
	case "?":
		if m.modal.Kind == ModalHelp {
			m.closeModal() // ? also closes help, §4.2
		}
	}
	return m, nil
}

// handlePaste inserts literal text, warning first when it is large. §7.2.
func (m Model) handlePaste(s string) (tea.Model, tea.Cmd) {
	if m.mode() != ModeComposing {
		// A bracketed paste arriving under an open overlay is DISCARDED, not
		// queued: an overlay traps every key, and text that landed in a textarea
		// the user cannot see would appear in the composer on close with nothing
		// naming where it came from. Silent is the right behaviour and the wrong
		// word for it to go unwritten — a reader looking for where the paste went
		// should find the answer here rather than infer it from mode().
		return m, nil
	}
	if len(s) > positiveOr(m.pasteWarnBytes, PasteWarnBytes) {
		m.askConfirm(ConfirmState{
			Prompt:  "Paste " + itoa(len(s)/1024) + "KB into the composer?",
			Action:  ConfirmLargePaste,
			Payload: s,
		})
		return m, nil
	}
	m.comp.InsertString(s)
	return m, nil
}

// applyConfirm carries out an accepted confirm action. ConfirmNewSession
// returns the Cmd that runs the app's NewSession off the Update goroutine; the
// transcript is reset only when its NewSessionDoneMsg reports success.
func (m Model) applyConfirm(c *ConfirmState, lay Layout) (Model, tea.Cmd) {
	switch c.Action {
	case ConfirmLargePaste:
		m.comp.InsertString(c.Payload)
	case ConfirmNewSession:
		if m.NewSession == nil {
			// No app behind the model (fixtures): there is nothing to wait for.
			m.resetForNewSession()
			return m, nil
		}
		// NewSession cancels the running turn and waits for it to stop, which
		// can take as long as a tool call, so it runs in a Cmd. Until the done
		// message arrives busy stays active: Enter is swallowed and Esc is a
		// no-op, so no Submit can race the swap.
		m.busy = Busy{Active: true, Verb: "new session"}
		m.newSessionPending = true
		newSession, take := m.NewSession, m.TakeNewSessionMsgs
		run := func() tea.Msg {
			// Wrap os.LookupEnv to convert (string, bool) to just string
			getenv := func(key string) string {
				v, _ := os.LookupEnv(key)
				return v
			}
			done := NewSessionDoneMsg{Err: newSession(getenv)}
			// The hook messages /new produced are taken here, on this goroutine and
			// right after NewSession returned, and travel with the done message: the
			// outbox cannot deliver them after the reset (milestone 8.5, D3, H45).
			if take != nil {
				done.Msgs = take()
			}
			return done
		}
		return m, tea.Batch(run, m.tickSpinnerOnce())
	case ConfirmClearGrants:
		if m.ClearGrants != nil {
			m.ClearGrants()
		}
	case ConfirmUndo:
		seq, err := strconv.Atoi(c.Payload)
		if err != nil || seq <= 0 || m.Undo == nil {
			// A payload that does not parse is never run: the undo is cancelled.
			m.endUndo()
			m.notice("undo cancelled")
			m.relayout(lay)
			return m, nil
		}
		// Undo writes files and runs git, so it runs in a Cmd. busy and undoPending
		// stay set until its UndoResultMsg arrives: Enter is swallowed, Esc is a
		// no-op and /new is refused, so nothing can race the restore.
		m.busy = Busy{Active: true, Verb: "undoing"}
		undo, session := m.Undo, c.Session
		run := func() tea.Msg { return undo(seq, session) }
		return m, tea.Batch(run, m.tickSpinnerOnce())
	}
	return m, nil
}

// resetForNewSession discards the transcript and per-session display state.
// pendingDiffSeq is advanced, never reset, so a /diff issued before /new can
// never match a sequence number issued after it.
func (m *Model) resetForNewSession() {
	m.tr = Transcript{}
	m.sel, m.pendingApproval = 0, 0
	m.clearApprovalRelease()
	m.expanded = map[ItemID]bool{}
	m.collapsed = map[ItemID]bool{}
	m.busy = Busy{}
	m.compacting = false
	m.undoPending = false
	m.turnEnding = false
	m.scroll.repin() // re-pin: a new session starts at the bottom
	m.pendingDiffSeq++
	m.pendingModelSeq++
	m.sess.Compacted = false
	m.status.Tokens = 0
	m.status.SessionTokensIn = 0
	m.status.SessionTokensOut = 0
	m.status.SessionTokensCacheR = 0
	m.status.SessionTokensCacheW = 0
	m.status.SessionCostUSD = 0
	m.status.SessionCostState = ""
	m.unknownModelNoticeShown = false
	// The notice went with the transcript that held it; the status segment is
	// computed from App state (ReadOnlyState) and is not touched.
	m.readOnlyNoticeShown = false
	if m.md != nil {
		m.md.reset()
	}
}

// openDetail opens the content or diff modal for the selected item. Only tool,
// approval and error cards have one; on anything else, a selected reply
// included, it returns the model unchanged.
func (m Model) openDetail(lay Layout) Model {
	it, _, ok := m.tr.Find(m.sel)
	if !ok {
		return m
	}
	switch it.Kind {
	case KindTool:
		// If this tool has a linked folded approval that is a patch, open the diff modal.
		if it.Tool.ApprovalItem != 0 {
			if approvalIt, _, found := m.tr.Find(it.Tool.ApprovalItem); found && approvalIt.Kind == KindApproval && approvalIt.Approval != nil {
				approval := approvalIt.Approval
				if approval.Folded() && approval.Kind == ApprovalPatch && len(approval.Diff) > 0 {
					m.openModal(ModalState{
						Kind: ModalDiff, Title: approval.DiffFilename, Source: approvalIt.ID,
						Lines: approval.Diff, Added: approval.Added, Removed: approval.Removed,
					})
					return m
				}
			}
		}
		m.openModal(ModalState{
			Kind: ModalContent, Title: it.Tool.Name + " " + it.Tool.Target,
			Source: it.ID, Lines: it.Tool.Out,
			Path: it.Tool.Target, ReadFile: it.Tool.Name == "read_file",
		})
	case KindApproval:
		switch it.Approval.Kind {
		case ApprovalPatch:
			// Patch approvals show a diff modal
			m.openModal(ModalState{
				Kind: ModalDiff, Title: it.Approval.DiffFilename, Source: it.ID,
				Lines: it.Approval.Diff, Added: it.Approval.Added, Removed: it.Approval.Removed,
			})
		case ApprovalCommand, ApprovalCommit:
			// Command and commit approvals show a content modal with detail lines (a
			// commit's are the message, the files and what is left out, which is where
			// a long message or file list scrolls)
			m.openModal(ModalState{
				Kind: ModalContent, Title: "approval detail",
				Source: it.ID, Lines: it.Approval.Detail,
			})
		case ApprovalLoop:
			// A loop card has no detail view: its whole body is on the card.
		}
	case KindError:
		m.openModal(ModalState{
			Kind: ModalContent, Title: it.Err.Kind, Source: it.ID, Lines: it.Err.Detail,
		})
	default:
		// User and assistant text, notices and thinking cards have no detail
		// view: `d` on them is a no-op rather than an empty modal.
	}
	return m
}

func (m Model) resolveApproval(o ApprovalOutcome, lay Layout) Model {
	it, _, ok := m.tr.Find(m.pendingApproval)
	if !ok {
		// Unreachable today: the transcript is append-only (no Transcript
		// method ever removes an item — see transcript.go), so a pendingApproval
		// set by receiveApprovalRequest always resolves here. Left in place as
		// a defensive guard rather than a panic if that ever changes. Because
		// this path never runs, it neither calls m.ResolveApproval nor removes
		// the approvalCards entry for m.pendingApprovalID; a future change that
		// makes items removable would need to account for both here too.
		m.pendingApproval = 0
		m.pendingApprovalID = 0
		m.clearApprovalRelease()
		return m
	}
	it.Approval.Outcome = o
	// Calculate the elapsed time from when the approval was requested to now.
	// Use m.now() instead of time.Now() so tests can inject a fake clock.
	if !it.Approval.RequestedAt.IsZero() {
		it.Approval.Elapsed = m.now().Sub(it.Approval.RequestedAt)
	}

	// If this approval is being folded (Approved or ApprovedSession with a linked tool),
	// and m.sel is pointing at this approval card, move selection to the linked tool.
	if (o == Approved || o == ApprovedSession) && it.Approval.ToolItem != 0 && m.sel == m.pendingApproval {
		m.sel = it.Approval.ToolItem
	}

	// Call back to app.Resolve() to unblock the approval goroutine.
	// Must never block. For ApprovedSession, the actual grant outcome will arrive
	// in an ApprovalResolvedMsg; the counter is incremented only then, after we
	// know whether the policy grant succeeded or failed.
	if m.ResolveApproval != nil {
		m.ResolveApproval(m.pendingApprovalID, o)
	}

	// app.Resolve only ever sends an ApprovalResolvedMsg when it attempted a
	// session grant (grantAttempted in app.go), which happens exactly when
	// o == ApprovedSession. For the other three outcomes — Approved, Rejected,
	// Cancelled — no confirmation is coming and updateApprovalOutcome will
	// never run for this approval ID, so its correlation entry would sit in
	// approvalCards for the rest of the process. Remove it here instead, while
	// a session grant's entry is left for updateApprovalOutcome to delete once
	// the confirmation arrives (it may still fail and resolve to Approved (allow-once)).
	if o != ApprovedSession {
		delete(m.approvalCards, m.pendingApprovalID)
	}

	m.pendingApproval = 0
	m.pendingApprovalID = 0
	m.clearApprovalRelease()
	m.tr.rev++
	m.relayout(lay)
	return m
}

// updateApprovalOutcome updates a pending approval card's outcome when the
// confirmed outcome arrives from app. This is necessary because a refused
// session grant still has outcome ApprovedSession from the user's
// keypress, but the card should show Approved (allow-once) when the grant fails.
//
// The card is now matched by m.approvalCards, keyed by the app-side approval
// ID and populated in receiveApprovalRequest when the card is created — the
// same shape toolCards already uses for ToolCompletedMsg.
//
// Two things ruled this out before. It cannot correlate through
// m.pendingApproval: resolveApproval calls back into app.Resolve
// synchronously and then clears pendingApproval before returning, while
// Resolve queues the confirmation through sendAsyncSequence and the app's
// outbox goroutine delivers it with program.Send (app.go), so the confirmation
// always arrives after the slot is empty. And
// it cannot correlate by treating msg.ID as a transcript item ID: msg.ID is
// the tool card's ID from the app's block ID counter (nextID in app.go, which
// also numbers text and thinking blocks) for run_command and apply_patch, which
// send ToolIDFrom(ctx) as the approval ID; only a zero ID gets a fresh value from
// the app's approval counter (approveID). Neither counter is the transcript's:
// the item IDs are a space those counters do not share — Transcript.Append counts
// every item, approvals included. In a hand-built message, or for a request sent
// with a zero ID, which Request replaces with a value from approveID, the
// approval ID can equal the approval card's item ID when the card is the
// transcript's first item, which is why converting that field straight to an
// ItemID looked correct in a transcript that starts empty.
func (m Model) updateApprovalOutcome(msg ApprovalResolvedMsg) Model {
	cardID, known := m.approvalCards[msg.ID]
	if !known {
		// No pending card tracked for this approval ID: already resolved, or
		// never requested through receiveApprovalRequest. Nothing to update.
		return m
	}
	delete(m.approvalCards, msg.ID)

	it, _, ok := m.tr.Find(cardID)
	if !ok || it.Kind != KindApproval || it.Approval == nil {
		// All three conditions are unreachable today, not merely defensive:
		// !ok would need a removed transcript item, and the transcript is
		// append-only (see the resolveApproval comment above); Kind !=
		// KindApproval and Approval == nil would need approvalCards to hold an
		// ID that was never written by receiveApprovalRequest, which is the
		// map's only writer and always stores an approval card's own ID with
		// a non-nil Approval. Kept as a guard against a future change to
		// either invariant rather than a panic, matching the style of the
		// early return above.
		return m
	}

	// Update the approval outcome to the confirmed value.
	it.Approval.Outcome = msg.Outcome

	m.tr.rev++
	m.relayout(m.layout())
	return m
}

// commitSettlingNotice is the transcript notice shown when Esc cancels a turn while
// its git_commit call is still running (review 5d-f W1).
const commitSettlingNotice = "cancelling: waiting for git_commit to finish before the turn ends (up to about 35 seconds)"

// cancelTurn is Esc (or Ctrl+C) while busy: it asks the app to cancel the turn and
// updates the transcript for it.
//
// Busy belongs to the turn until its ending message, so every Esc sets turnEnding
// and keeps busy: the turn's late ending message, queued behind the outbox backlog,
// must not be able to land on a turn the user started after Esc (esc-stale-ending
// design, sections 1 and 4). Update holds busy while turnEnding is set, so Enter
// sends nothing until TurnCancelledMsg, TurnCompleteMsg or TurnErrorMsg clears it.
//
// When CommitSettling reports a git_commit call running, the turn cannot end until
// the call settles, so the label is "finishing git commit", a notice says why once,
// and running tool cards are left running, since they are; the turn's ending message
// (turnCancelled) settles them. Otherwise the label is "cancelling" and the running
// cards and the streaming reply are marked cancelled at once.
func (m Model) cancelTurn() Model {
	// A new session is already cancelling the turn itself, and its done
	// message clears busy.
	if m.newSessionPending {
		return m
	}
	// An undo has no turn to cancel and cannot be interrupted; its result message
	// clears busy.
	if m.undoPending {
		return m
	}
	if m.Cancel != nil {
		m.Cancel()
	}
	// A cancelled manual compaction still ends with its ManualCompactMsg
	// ("compaction cancelled"); clearing busy here would let a Submit start
	// while the compaction goroutine is still unwinding.
	if m.compacting {
		return m
	}
	if m.turnEnding {
		// A second Esc: Cancel was called again above (harmless); nothing new to show.
		return m
	}
	m.turnEnding = true
	if m.CommitSettling != nil && m.CommitSettling() {
		m.notice(commitSettlingNotice)
		m.busy = Busy{Active: true, Verb: "finishing git commit"}
		m.stopStreaming()
		m.relayout(m.layout())
		return m
	}
	m.busy = Busy{Active: true, Verb: "cancelling"}
	return m.markCardsCancelled()
}

// turnCancelled handles TurnCancelledMsg, the app's report that a turn ended
// cancelled. Unlike cancelTurn it never calls Cancel: the turn it reports is over,
// and the message can arrive after a later turn began, which Cancel would cut off.
// It clears turnEnding and, unless /new, /undo or /compact owns busy, clears busy and
// marks what was still running as cancelled.
func (m Model) turnCancelled() Model {
	m.turnEnding = false
	if m.newSessionPending || m.undoPending || m.compacting {
		return m
	}
	return m.markTurnCancelled()
}

// stopStreaming ends every reply that is still streaming, as a cancelled one.
func (m *Model) stopStreaming() {
	for _, it := range m.tr.Items() {
		if it.Kind == KindAssistant && it.Text.Streaming {
			it.Text.Streaming = false
			it.Text.Source = it.Text.Raw // as in TurnCompleteMsg
			it.Text.Raw = ""
			it.Text.Cancelled = true
		}
	}
}

// markTurnCancelled clears busy and settles the turn's cards: see markCardsCancelled.
// It is the tail of the turn's TurnCancelledMsg.
func (m Model) markTurnCancelled() Model {
	m.busy = Busy{}
	return m.markCardsCancelled()
}

// markCardsCancelled marks running tool cards cancelled and ends the streaming
// reply, then rebuilds the transcript. It leaves busy alone: cancelTurn keeps it
// until the ending message, and markTurnCancelled clears it.
func (m Model) markCardsCancelled() Model {
	// When a turn is cancelled via Esc from the composer while the composer is
	// busy, any pending approval must be resolved. However, that approval is
	// already in ModeApprovalPending, so the keystroke that triggered the
	// cancellation reached keyApproval instead of keyComposing. Therefore,
	// m.pendingApproval and m.pendingApprovalID are never set when cancelTurn
	// runs. The turn context cancellation in app.Request will unblock the
	// approval goroutine automatically (architecture.md §5).

	for _, it := range m.tr.Items() {
		if it.Kind == KindTool && it.Tool.State == StateRunning {
			it.Tool.State = StateCancelled
		}
	}
	m.stopStreaming()
	// A reply that was streaming is now a finished one, which draws differently
	// (rendered markdown, the cancelled marker), so the flattened transcript is
	// rebuilt here rather than at the next message.
	m.relayout(m.layout())
	return m
}

// submit sends the composer's contents.
//
// The user's own message goes through appendBlock like anything else, so from a
// scrolled-up composer it briefly takes the "n new" count — and the re-pin two
// lines below clears it again within the same keystroke. That ordering is the
// §2.4 rule rather than an accident of it: sending is a re-pin trigger, so by
// the time the frame is drawn the viewport is at the bottom and there is
// nothing unread below the fold to point at.
func (m Model) submit(lay Layout) (tea.Model, tea.Cmd) {
	v := strings.TrimRight(m.comp.Value(), "\n")
	if strings.TrimSpace(v) == "" {
		return m, nil
	}
	if cmd, args, ok := parseSlash(v); ok {
		m.comp.addHistory(v)
		m.comp.Reset()
		return m.runSlash(cmd, args, lay)
	}
	m.comp.addHistory(v)
	m.comp.Reset()
	return m.sendUser(v, lay)
}

// sendUser shows text as the user's message and hands it to Submit, and starts
// the busy state. It is the tail of an ordinary submit and of a custom command,
// so both take the same path. The text is trimmed once and that one value is
// both shown and sent; the user block holds it as SanitizeLines returns it. For
// a custom command the text is command.Expand's result, which holds no tab and
// nothing command.FirstUndisplayable refuses (and, for a project command, a
// body that command.FirstNonASCII accepts); TestUserBlockShowsWhatSubmitReceives,
// TestAcceptedScriptsRoundTrip and TestProjectCommandRoundTrip show the user
// block equal to it. Typed text is shown as sanitised. Wrapping, and the
// ASCII-mode glyph folding the render stage applies, change how the stored text
// is drawn, not what is stored.
func (m Model) sendUser(text string, lay Layout) (tea.Model, tea.Cmd) {
	text = strings.TrimSpace(text)
	m.appendBlock(Item{Kind: KindUser, Text: &TextBlock{Lines: SanitizeLines(text)}})
	m.scroll.repin() // re-pin: sending returns to the bottom
	m.busy = Busy{Active: true, Verb: "thinking"}
	if m.Submit != nil {
		m.Submit(text)
	}
	m.relayout(lay)
	return m, nil
}

// runSlash executes one slash command. ui-spec §6.
//
// The re-pin sits on the shared tail rather than in submit or in each arm.
// submit would be wrong because it cannot see which arm ran: the hint-only path
// for an unknown command produces nothing in the transcript, and its answer is
// already on screen in the composer. Re-pinning that would throw away a scroll
// position to report a typo. Per-arm would be wrong the other way: it is one
// fact about slash commands, not a rule every arm has to remember, and the next
// arm added is the one that would forget it.
//
// So the tail covers every arm that produces something — a notice, a modal, a
// confirm, or a tool invocation whose card arrives later — and the hint-only
// path returns before reaching it. ui-spec §2.4 lists sending a message as a
// re-pin trigger and §3.1 renders a slash invocation as a message, so the two
// agree.
//
// Returning early is not by itself the distinction: /quit returns early too, and
// re-pinning a program that is on its way out would be pointless rather than
// wrong. What the hint-only path has in common is that its whole answer is
// already on screen in the composer, so moving the viewport would cost the
// reader their place to tell them about a typo. Any arm added here that puts
// something in the transcript belongs on the tail.
//
// The unknown-command path does not relayout, and does not need to: setting a
// hint adds a composer row and so changes the geometry, and dispatchKey rebuilds
// whenever the layout a handler leaves behind differs from the one it was given.
// /copy is also hint-only and also returns before the tail. copyCommand sets
// its hint inside the key path, where dispatchKey rebuilds the layout; the
// CopyResultMsg case relayouts itself, because a copy's result arrives as a
// message, outside dispatchKey.
//
// /help, /hooks and /diff need nothing extra: they open a modal over a transcript that
// is now pinned underneath, so closing it lands at the bottom. /diff opens its
// modal when its DiffResultMsg arrives, and that case re-pins as well. /new needs
// nothing extra either — resetForNewSession re-pins for its own reason (a new
// session starts at the bottom), and this re-pin also covers the paths where /new
// has not reset yet: the confirm prompt, and the NewSession Cmd still running.
func (m Model) runSlash(cmd, args string, lay Layout) (tea.Model, tea.Cmd) {
	var later tea.Cmd // set by an arm whose answer arrives later as a message
	// /hooks is a command only while a hook is configured (Model.Hooks is set). With
	// none, the arm below must not match, so the name is looked up as any other
	// unknown name: a custom command of that name runs, else it is the unknown-command
	// hint. The default arm reads cmd, not name, for that reason.
	name := cmd
	if cmd == HooksCommand && m.Hooks == nil {
		name = ""
	}
	switch name {
	case "help":
		m.openModal(ModalState{Kind: ModalHelp, Title: "help", Lines: helpLinesFor(m.builtinNames(), m.custom...)})
	case "quit", "exit":
		return m.quitWith(QuitExit)
	case "new":
		if m.undoPending {
			// A /new during an undo would change the session under the plan the user
			// is confirming. The confirm and busy already keep the composer closed;
			// this is the guard behind them.
			m.notice("cannot start a new session while /undo is running")
		} else if m.busy.Active {
			m.askConfirm(ConfirmState{
				Prompt: "Discard the running turn and start a new session?",
				Action: ConfirmNewSession,
			})
		} else {
			m, later = m.applyConfirm(&ConfirmState{Action: ConfirmNewSession}, lay)
		}
	case "approvals":
		// Get the real grants from the policy
		grants := []string{}
		if m.GetGrants != nil {
			grants = m.GetGrants()
		}

		if len(grants) == 0 {
			m.notice("no active session grants")
		} else {
			// Cleaning each grant first stops an escape sequence spanning two grants
			// (TestApprovalsNoticeKeepsGrantsAroundEscapes).
			sanitisedGrants := make([]string, len(grants))
			for i, g := range grants {
				sanitisedGrants[i] = SanitizeSingleLine(g)
			}
			grantsText := strings.Join(sanitisedGrants, ", ")
			m.notice("Active session grants: " + grantsText)
			// Offer to clear the grants
			m.askConfirm(ConfirmState{
				Prompt: "Clear " + itoa(len(grants)) + " session grants?",
				Action: ConfirmClearGrants,
			})
		}
	case "status":
		var info StatusInfoMsg
		if m.StatusInfo != nil {
			info = m.StatusInfo()
		}

		parts := []string{
			"model " + m.status.Model,
			"endpoint " + info.Endpoint,
		}
		// The active agent profile: omitted for none.
		if info.Agent != "" {
			parts = append(parts, "agent "+SanitizeSingleLine(info.Agent))
		}
		// Patch approval: worded by the app, shown as given when it is not empty.
		if info.Patches != "" {
			parts = append(parts, SanitizeSingleLine(info.Patches))
		}
		parts = append(parts,
			"base_url "+info.BaseURLHost,
			"key source "+info.KeySource,
		)
		if info.ProxyHost != "" {
			parts = append(parts, "proxy "+info.ProxyHost)
		}
		if info.ContextFile != "" {
			parts = append(parts, "context "+info.ContextFile+" "+itoa(info.ContextSize)+" bytes")
		} else {
			parts = append(parts, "context none")
		}
		parts = append(parts, "branch "+m.sess.Branch)

		// Dirty count: shown at 0; "?" when DirtyCount is negative (git failed).
		dirtyText := itoa(info.DirtyCount)
		if info.DirtyCount < 0 {
			dirtyText = "?"
		}
		parts = append(parts, "dirty "+dirtyText)

		// Session ID
		parts = append(parts, "session "+info.SessionID)

		// Token totals: in out cache
		parts = append(parts, "tokens in "+itoa(info.TokensIn)+" out "+itoa(info.TokensOut)+" cache "+itoa(info.TokensCache))

		// Cache waste: worded by the app, shown as given when it is not empty
		if info.CacheWaste != "" {
			parts = append(parts, "cache waste "+info.CacheWaste)
		}

		// Quota: worded by the app (each window, used of limit, unit and percent,
		// with "over quota" at 100% or more), shown as given when it is not empty.
		if info.Quota != "" {
			parts = append(parts, "quota "+SanitizeSingleLine(info.Quota))
		}

		// Budget line: worded by the app, shown as given when it is not empty
		if info.Budget != "" {
			parts = append(parts, "budget "+info.Budget)
		}

		// Project files trust: worded by the app, shown as given when it is not empty
		if info.ProjectTrust != "" {
			parts = append(parts, info.ProjectTrust)
		}

		// Compact role: where the summary request goes, worded here from the
		// app's facts; omitted when the app names no endpoint.
		if info.CompactEndpoint != "" {
			if info.CompactUnusable {
				parts = append(parts, "compact "+info.CompactEndpoint+" not usable; main used")
			} else {
				parts = append(parts, "compact "+info.CompactEndpoint+"/"+info.CompactModel)
			}
		}

		// Compaction percent
		if info.CompactionPercent >= 0 {
			parts = append(parts, "compaction "+itoa(info.CompactionPercent)+"%")
		} else {
			parts = append(parts, "compaction —")
		}

		// Active grants
		if info.ActiveGrants > 0 {
			parts = append(parts, "grants "+itoa(info.ActiveGrants))
		} else {
			parts = append(parts, "grants none")
		}

		text := strings.Join(parts, " "+m.gly.Bullet+" ")
		if info.ShowDataFlowNotice {
			text += " " + m.gly.Bullet + " " + DataFlowNotice
		}
		m.notice(text)
	case "model":
		later = m.modelCommand() // the picker opens now; discovery answers later
	case "agent":
		m.agentCommand()
	case "patches":
		m.patchesCommand(args)
	case "diff":
		if m.GetDiff == nil {
			m.notice("working tree diff not available")
		} else {
			// git runs in a Cmd, never on the Update goroutine; the answer
			// comes back as a DiffResultMsg. Increment the sequence number so
			// late results from earlier /diff invocations are ignored (W-B).
			m.pendingDiffSeq++
			currSeq := m.pendingDiffSeq
			getDiff := m.GetDiff
			later = func() tea.Msg { return DiffResultMsg{Result: getDiff(), Seq: currSeq} }
		}
	case "files":
		var text string
		if m.GetTouchedFiles == nil {
			text = "file tracking not available"
		} else {
			files := m.GetTouchedFiles()
			if len(files) == 0 {
				text = "no files touched this session"
			} else {
				text = "files touched this session: " + strings.Join(files, ", ")
			}
		}
		m.notice(SanitizeSingleLine(text))
	case "copy":
		// Every outcome is a hint or a background copy, so /copy is on the
		// hint-only path: it returns before the re-pin below and never moves
		// the viewport. ui-spec §2.4, §6.
		return m.copyCommand(args)
	case "compact":
		// Check if a turn is in flight; refuse to compact while busy
		if m.busy.Active {
			m.notice("cannot compact while a turn is running")
		} else if m.ManualCompact == nil {
			m.notice("nothing to compact yet")
		} else {
			// The callback blocks until compaction has finished and returns the
			// real outcome, so it runs in a Cmd and its return value is the
			// message. busy stays active until that message arrives.
			m.busy = Busy{Active: true, Verb: "compacting"}
			m.compacting = true
			compactFn := m.ManualCompact
			later = tea.Batch(func() tea.Msg { return compactFn() }, m.tickSpinnerOnce())
		}

	case "reload":
		m.reloadCommands()

	case "undo":
		switch {
		case args != "":
			// Hint-only, like an unknown command: nothing is added to the transcript.
			m.setHint("/undo takes no arguments", false)
			return m, nil
		case m.undoPending:
			m.notice("an undo is already in progress")
		case m.busy.Active:
			m.notice("cannot undo while a turn is running")
		case m.UndoPlan == nil:
			m.notice("undo not available")
		default:
			// UndoPlan reads the session file and runs git, so it runs in a Cmd and
			// its UndoPlanMsg is the answer. busy stays active until the undo ends.
			m.busy = Busy{Active: true, Verb: "undoing"}
			m.undoPending = true
			plan := m.UndoPlan
			later = tea.Batch(func() tea.Msg { return plan() }, m.tickSpinnerOnce())
		}

	case HooksCommand:
		// Registered only when a hook is configured (see name above). The modal is
		// the whole answer, over a transcript that is pinned underneath by the tail.
		if args != "" {
			// Hint-only, like /undo with arguments: nothing is added to the transcript.
			m.setHint("/hooks takes no arguments", false)
			return m, nil
		}
		m.openHooksView()

	default:
		// A custom Markdown command is looked up only here, after every
		// built-in arm has missed, so a custom file cannot take a built-in's
		// name. The typed name is matched in ASCII lower case, as file names
		// are folded. Its expansion is sent as the user's message, and the
		// transcript shows that same string.
		if c, ok := m.findCustom(asciiLower(cmd)); ok {
			text, err := command.Expand(c, args)
			if err == nil {
				return m.sendUser(text, lay)
			}
			if errors.Is(err, command.ErrEmptyExpansion) {
				m.notice("/" + c.Name + " expands to nothing, so nothing was sent")
			} else {
				// The body fails its source's rule, or the arguments or
				// their join with the body fail the operator-text rule;
				// nothing was submitted.
				m.notice("/" + c.Name + " was not sent: " + err.Error())
			}
			break
		}
		// Unknown commands get a dim inline hint, never an error card, and are
		// never sent to the model. ui-spec §6.
		m.setHint("unknown command /"+cmd, false)
		return m, nil
	}
	m.scroll.repin() // re-pin: a slash command is a request, so its answer is shown
	m.relayout(lay)
	return m, later
}

// asciiLower lower-cases the ASCII letters of s and leaves every other rune
// alone. Custom names are ASCII, so the typed name is folded the same way and a
// letter that only lower-cases to ASCII, such as the Kelvin sign, does not match.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// findCustom returns the custom command named name.
func (m Model) findCustom(name string) (command.Command, bool) {
	for _, c := range m.custom {
		if c.Name == name {
			return c, true
		}
	}
	return command.Command{}, false
}

// noReloadNotice is what /reload shows when no Reload route is wired.
const noReloadNotice = "custom commands are not available"

// reloadCommands runs /reload: it replaces the custom commands with what Reload
// returns, then shows "reloaded N custom commands" and one notice per warning,
// in the order Reload gave them.
func (m *Model) reloadCommands() {
	if m.Reload == nil {
		m.notice(noReloadNotice)
		return
	}
	cmds, warnings := m.Reload()
	m.custom = cmds
	m.notice(fmt.Sprintf("reloaded %d custom commands", len(cmds)))
	for _, w := range warnings {
		m.notice(w)
	}
}

// The notices /model shows when it does not open the picker, and when Enter
// finds no route to the App.
const (
	modelBusyNotice      = "cannot switch model while a turn or compaction is running"
	noModelChoicesNotice = "no model to switch to: no endpoint has an API key set"
	noModelSwitchNotice  = "model switching is not available"
)

// modelCommand is /model. While busy (a turn, or a compaction, which sets busy
// too) it shows modelBusyNotice and opens nothing. With no choices it shows
// noModelChoicesNotice. Otherwise it opens the picker with the current
// endpoint's row selected, or the first row when none is marked current. One
// choice still opens the picker.
//
// The picker opens at once with the configured choices. When DiscoverModels is
// wired, modelCommand also returns a Cmd that runs it, off the Update goroutine
// because it makes network requests; its answer comes back as a ModelDiscoveredMsg
// and applyModelDiscovery adds the discovered rows to the picker if it is still
// open. The picker shows no "asking" state while it waits: the TUI does not know
// which endpoints discover, and rows that appear a moment later need no notice.
// Each /model takes a new sequence number, so an answer to an earlier one is
// ignored.
func (m *Model) modelCommand() tea.Cmd {
	if m.busy.Active {
		m.notice(modelBusyNotice)
		return nil
	}
	var picks []ModelChoice
	if m.ModelChoices != nil {
		picks = m.ModelChoices()
	}
	if len(picks) == 0 {
		m.notice(noModelChoicesNotice)
		return nil
	}
	lines, sel := modelPickerLines(picks)
	m.openModal(ModalState{Kind: ModalPicker, Title: "model", Lines: lines, Picks: picks, Sel: sel})
	m.keepSelectionInView(m.layout())
	if m.DiscoverModels == nil {
		return nil
	}
	m.pendingModelSeq++
	seq, discover := m.pendingModelSeq, m.DiscoverModels
	return func() tea.Msg { return ModelDiscoveredMsg{Seq: seq, Result: discover()} }
}

// discoveredMarker follows a discovered row's label in the /model picker. It is
// not part of the label: pickerRow draws it after the label is cut, so it stays
// whole whatever the width or the id.
const discoveredMarker = " (discovered)"

// modelPickerLines returns the picker's label for each pick, in order, and the
// index of the pick marked current (0 when none is). A label is the endpoint and
// model after SanitizeSingleLine, since a discovered model id is server text. The
// markers are not in the label (see pickerRow).
func modelPickerLines(picks []ModelChoice) (lines []string, sel int) {
	lines = make([]string, len(picks))
	for i, p := range picks {
		lines[i] = SanitizeSingleLine(p.Endpoint + "/" + p.Model)
		if p.Current {
			sel = i
		}
	}
	return lines, sel
}

// skippedIDsReason is the reason in the notice for ids discovery left out. It
// matches model.SkippedIDsReason; internal/tui imports no model package.
const skippedIDsReason = "too long or containing spaces or control characters"

// applyModelDiscovery shows a finished discovery: one notice per endpoint that
// failed, naming it and the reason (both through SanitizeSingleLine, since the
// reason can hold server text), one notice per endpoint that had ids skipped,
// naming it and how many, and, when the /model picker is still open, the
// discovered rows added to it. A row goes straight after the last row of its
// endpoint, or at the end when the picker has no row of that endpoint, and a row
// the picker already holds (the model in use, which ModelChoices lists) is not
// added twice. The selection stays on the row it was on. A picker that was closed,
// or replaced by another view, gets no rows.
func (m *Model) applyModelDiscovery(r ModelDiscovery) {
	for _, f := range r.Failures {
		m.notice("model discovery failed for " + SanitizeSingleLine(f.Endpoint) + ": " + SanitizeSingleLine(f.Reason))
	}
	for _, s := range r.Skipped {
		m.notice("skipped " + strconv.Itoa(s.Count) + " model ids from " + SanitizeSingleLine(s.Endpoint) + ": " + skippedIDsReason)
	}
	md := m.modal
	if md == nil || md.Kind != ModalPicker || len(md.Picks) == 0 || len(md.Agents) > 0 || len(r.Choices) == 0 {
		return
	}
	held := make(map[[2]string]bool, len(md.Picks))
	for _, p := range md.Picks {
		held[[2]string{p.Endpoint, p.Model}] = true
	}
	merged := slices.Clone(md.Picks)
	selected := merged[md.Sel]
	for _, c := range r.Choices {
		key := [2]string{c.Endpoint, c.Model}
		if held[key] {
			continue
		}
		held[key] = true
		at := len(merged)
		for i := len(merged) - 1; i >= 0; i-- {
			if merged[i].Endpoint == c.Endpoint {
				at = i + 1
				break
			}
		}
		merged = slices.Insert(merged, at, c)
	}
	lines, _ := modelPickerLines(merged)
	sel := md.Sel
	for i, p := range merged {
		if p.Endpoint == selected.Endpoint && p.Model == selected.Model {
			sel = i
			break
		}
	}
	md.Picks, md.Lines, md.Sel = merged, lines, sel
	m.keepSelectionInView(m.layout())
}

// The notices /agent shows when it does not open the picker, and when Enter
// finds no route to the App.
const (
	agentBusyNotice     = "cannot switch agent while a turn or compaction is running"
	noAgentsNotice      = "agent profiles are not available"
	noAgentSwitchNotice = "agent switching is not available"
)

// agentCommand is /agent. While busy (a turn, or a compaction, which sets busy
// too) it shows agentBusyNotice and opens nothing. With no route to the App, or no
// rows, it shows noAgentsNotice. Otherwise it opens the picker with the profile in
// use selected, or the first row when none is marked.
//
// A row reads "name  source  description", each part cleaned as a single line
// (SanitizeSingleLine, which draws a tab as spaces) because the UI cannot tell
// which of the strings came from files; pickerRow cuts the row to the modal's
// width. The "none" row has no source, so it reads "none  no profile".
func (m *Model) agentCommand() {
	if m.busy.Active {
		m.notice(agentBusyNotice)
		return
	}
	var picks []AgentChoice
	if m.AgentChoices != nil {
		picks = m.AgentChoices()
	}
	if len(picks) == 0 {
		m.notice(noAgentsNotice)
		return
	}
	lines := make([]string, len(picks))
	sel := 0
	for i, p := range picks {
		row := SanitizeSingleLine(p.Name)
		if p.Source != "" {
			row += "  " + SanitizeSingleLine(p.Source)
		}
		if p.Description != "" {
			row += "  " + SanitizeSingleLine(p.Description)
		}
		lines[i] = row
		if p.Current {
			sel = i
		}
	}
	m.openModal(ModalState{Kind: ModalPicker, Title: "agent", Lines: lines, Agents: picks, Sel: sel})
	m.keepSelectionInView(m.layout())
}

// The notices /patches shows when it cannot answer or change the level.
const (
	patchesBusyNotice = "cannot change the patch level while a turn or compaction is running"
	noPatchesNotice   = "patch levels are not available"
)

// patchesCommand is /patches. With no argument it shows the session's patch
// level and the configured one, and why the level in force differs when it does.
// With one it sets the session's level to ask, edits, files or all through
// SetPatchLevel and shows the result. It never writes the config, and it cannot
// pass the denylist: that is refused before any approval is asked.
//
// While busy (a turn, or a compaction, which sets busy too) it changes nothing
// and shows patchesBusyNotice, as /model and /agent do; with no route to the App
// it shows noPatchesNotice. The App's own refusals, a stricter agent profile
// among them, are shown with the error's text. More than one argument is refused
// with a usage line. Every string comes from the App's fixed names, except an
// error's text, which is cleaned as a single line.
func (m *Model) patchesCommand(args string) {
	if m.PatchLevels == nil || m.SetPatchLevel == nil {
		m.notice(noPatchesNotice)
		return
	}
	if args == "" {
		m.notice(patchLevelsText(m.PatchLevels()))
		return
	}
	if strings.ContainsAny(args, " \t") {
		m.notice("usage: /patches [ask|edits|files|all]")
		return
	}
	if m.busy.Active {
		m.notice(patchesBusyNotice)
		return
	}
	if err := m.SetPatchLevel(args); err != nil {
		m.notice(SanitizeSingleLine(err.Error()))
		return
	}
	m.notice(patchLevelsText(m.PatchLevels()))
}

// patchLevelsText words the /patches answer: "patch level edits (configured
// ask)", with the level in force and the reason when another Kirsch or a stricter
// agent profile holds it at ask.
func patchLevelsText(info PatchLevelsInfo) string {
	text := "patch level " + SanitizeSingleLine(info.Session)
	if info.Configured != info.Session {
		text += " (configured " + SanitizeSingleLine(info.Configured) + ")"
	}
	if info.Reason != "" {
		text += "; in force: " + SanitizeSingleLine(info.Effective) + ", " + SanitizeSingleLine(info.Reason)
	}
	return text
}

// keepSelectionInView moves the picker's scroll offset the least that shows the
// selected row. A picker line is one display row, so a row's index is its
// offset. The layout is the one the modal is drawn in, which has the overlay
// flag set, so modalExtent reads the body height the box will draw.
func (m *Model) keepSelectionInView(lay Layout) {
	_, bodyH := m.modalExtent(lay)
	if bodyH < 1 {
		return
	}
	switch {
	case m.modal.Sel < m.modal.Off:
		m.modal.Off = m.modal.Sel
	case m.modal.Sel >= m.modal.Off+bodyH:
		m.modal.Off = m.modal.Sel - bodyH + 1
	}
}

// keyPicker handles a key in the /model picker, or the /agent picker when the
// modal holds Agents. Up and Down move the selection (k and j as in other modals)
// and keep it on screen; Enter applies it; Esc and Ctrl+C close the picker with no
// change. Every other key does nothing.
//
// At the rung where the height ladder draws no body (modalExtent reports a body
// height below one), no row is on screen, so Up, Down, j, k and Enter do
// nothing and only Esc and Ctrl+C act. The footer at that rung names Esc and no
// other key.
//
// Enter closes the picker and calls SetMainEndpoint with the selected endpoint,
// SetMainModel with the endpoint and model id of a selected discovered row, or
// SetAgent with the selected agent's name. An error from it, ErrModelSwitchBusy
// or ErrAgentSwitchBusy included, is shown as a notice with the error's own text;
// on success nothing is shown here, because the App's ModelChangedMsg or
// AgentChangedMsg updates the status bar.
func (m Model) keyPicker(k tea.KeyMsg, lay Layout) (tea.Model, tea.Cmd) {
	md := m.modal
	switch k.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		m.closeModal()
		return m, nil
	}
	if _, bodyH := m.modalExtent(lay); bodyH < 1 {
		return m, nil
	}
	switch k.Type {
	case tea.KeyUp:
		md.Sel = maxInt(0, md.Sel-1)
	case tea.KeyDown:
		md.Sel = minInt(md.pickCount()-1, md.Sel+1)
	case tea.KeyEnter:
		agentPick := len(md.Agents) > 0
		var name string
		var pick ModelChoice
		if agentPick {
			name = md.Agents[md.Sel].Name
		} else {
			pick = md.Picks[md.Sel]
			name = pick.Endpoint
		}
		m.closeModal()
		switch {
		case agentPick && m.SetAgent == nil:
			m.notice(noAgentSwitchNotice)
		case agentPick:
			if err := m.SetAgent(name); err != nil {
				m.notice(err.Error())
			}
		case pick.Discovered && m.SetMainModel == nil:
			m.notice(noModelSwitchNotice)
		case pick.Discovered:
			// The id is passed as the server sent it: only its display is cleaned.
			if err := m.SetMainModel(pick.Endpoint, pick.Model); err != nil {
				m.notice(err.Error())
			}
		case m.SetMainEndpoint == nil:
			m.notice(noModelSwitchNotice)
		default:
			if err := m.SetMainEndpoint(name); err != nil {
				m.notice(err.Error())
			}
		}
		m.scroll.repin()
		m.relayout(m.layout())
		return m, nil
	default:
		switch string(k.Runes) {
		case "k":
			md.Sel = maxInt(0, md.Sel-1)
		case "j":
			md.Sel = minInt(md.pickCount()-1, md.Sel+1)
		}
	}
	m.keepSelectionInView(lay)
	return m, nil
}

// applyDiffResult shows a finished /diff: an error or clean-tree notice, or the
// diff in a modal. If another overlay (modal or confirm prompt) is open by the time
// the result arrives, the diff is not allowed to replace it and a notice asks for
// /diff again instead.
func (m *Model) applyDiffResult(r DiffResult) {
	switch {
	case r.Err != "":
		m.notice(SanitizeSingleLine(r.Err))
	case len(r.Lines) == 0:
		m.notice("working tree clean")
	case m.overlayOpen():
		m.notice("working tree diff finished while another view was open; run /diff again")
	default:
		// The callback is an input boundary, so every line is sanitised here
		// too (ui-spec §7.1); a line with an embedded newline becomes one row.
		lines := make([]string, 0, len(r.Lines)+1)
		for _, l := range r.Lines {
			lines = append(lines, SanitizeSingleLine(l))
		}
		if r.Truncated {
			marker := m.gly.Trunc + " truncated"
			if r.CapBytes > 0 {
				marker += " — " + itoa(r.CapBytes>>10) + " KiB cap"
			}
			lines = append(lines, marker)
		}
		m.openModal(ModalState{
			Kind:     ModalDiff,
			Title:    "working tree",
			Lines:    lines,
			Added:    r.Added,
			Removed:  r.Removed,
			WorkTree: true,
		})
	}
}

// unknownModelNotice is the transcript notice for a model missing from the
// model table (ui-spec §7.5).
const unknownModelNotice = "cost display unavailable, conservative budget in use"

// notice appends a one-line notice, sanitised as a single line as it is stored,
// so each line of the source text longer than MaxRenderedLineWidth is cut there
// with a "⋯" (ui-spec §7.1). renderNotice draws it through wrap, which strips
// no escapes or control characters (view.go), so the text is cleaned here.
func (m *Model) notice(text string) {
	m.appendBlock(Item{Kind: KindNotice, Notice: &NoticeCard{Text: SanitizeSingleLine(text)}})
}

// lineSeparators turns the Unicode line and paragraph separators into a bullet, as
// IsControl does for the other characters that can break a terminal line.
// SanitizeSingleLine leaves U+2028 and U+2029 alone, and the nudge card shows text
// from the operator's config, so it cleans them itself.
var lineSeparators = strings.NewReplacer("\u2028", "·", "\u2029", "·")

// nudgeArg writes one argv element for the card: as it is, or in double quotes
// (strconv.Quote) when it is empty or holds a space, tab, double quote or
// backslash, so an empty argument is not lost. The result is for reading, not for
// pasting into a shell.
func nudgeArg(arg string) string {
	if arg == "" || strings.ContainsAny(arg, " \t\"\\") {
		return strconv.Quote(arg)
	}
	return arg
}

// nudgeText builds the words of the verify nudge card from the message's facts: how
// many patches were applied with no command run since, and the configured test
// command, if any. It states facts and names the command; it gives no instruction
// and does not speak as the model. The result is cleaned as a single line (escape
// sequences, newlines, other control characters, and U+2028 and U+2029 removed or
// replaced), so a hostile command string cannot reach the screen raw. m.notice
// cleans the text again; this first pass is kept so the text is already clean
// when nudgeText is tested directly.
func nudgeText(n NudgeMsg) string {
	patches := strconv.Itoa(n.Patches) + " patches applied"
	if n.Patches == 1 {
		patches = "1 patch applied"
	}
	text := patches + "; no command has run since the last patch. "
	if len(n.Command) == 0 {
		text += "No test command is set ([verify] test_command)."
	} else {
		parts := make([]string, len(n.Command))
		for i, a := range n.Command {
			parts[i] = nudgeArg(a)
		}
		text += "Test command: " + strings.Join(parts, " ")
	}
	return SanitizeSingleLine(lineSeparators.Replace(text))
}
