package main

// The command-line side of `kirsch run --shadow` (m8-d4, design note
// plan/milestones/m8-d4-shadow-design.md): the start check that no file Kirsch
// writes lies inside the repository, the two start notices, and the report that
// lists the proposed patches. The App's side (the closed tool set, the proposals) is
// internal/app/shadow.go; the flag and the wiring are in run.go and run_driver.go.

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/event"
	"github.com/djm56/kirsch/internal/session"
	"github.com/djm56/kirsch/internal/telemetry"
	"github.com/djm56/kirsch/internal/textsafe"
	"github.com/djm56/kirsch/internal/workspace"
)

// shadowNoticeAlways is the first start notice of a shadow run. Its prefix,
// "shadow run:", is fixed so a program can match it (design note section 7.1).
const shadowNoticeAlways = "shadow run: patches are proposed and not applied, commands are refused, hooks are not run"

// shadowNoticeNoFile is the second start notice, sent only when no --approve file was
// given: such a run denies every patch and proposes none.
const shadowNoticeNoFile = "shadow run: no approval file, so every patch is denied and none is proposed; pass --approve <file> with a patches answer to get proposals (kirsch run -h)"

// shadowStartNotices returns the notices a shadow run sends at start, in order. The
// first is always sent; the second only when no approval file was given.
func shadowStartNotices(haveApprovalFile bool) []string {
	if haveApprovalFile {
		return []string{shadowNoticeAlways}
	}
	return []string{shadowNoticeAlways, shadowNoticeNoFile}
}

// shadowStartCheck refuses to start a shadow run when a path Kirsch itself writes
// lies inside the workspace, the repository's git directory or its common
// directory. The guarantee of a shadow run is that those trees are unchanged
// (design note section 2), and the session file, the index, the usage and quota
// files, the lock and the debug log are written by every run: if one of them were
// inside, the run would change the tree by running.
//
// It checks the data root (session.StateRoot of [session] storage_dir) and the debug
// log's path (telemetry.DefaultPath) whether or not the log is switched on, so the
// check does not lean on the settings telemetry.New reads separately. Each path is
// judged by file identity (dataRootInsideWorkspace, which walks up from the nearest
// existing ancestor), so a symlink or another spelling of the same place is caught.
// It fails closed: an error resolving storage_dir, reading the git directories, or
// walking any path refuses the start.
//
// It writes nothing and runs before telemetry.New, the first writer of a run. home
// is the user's home folder as startRun has it.
func shadowStartCheck(ws *workspace.Workspace, cfg config.Config, home string) error {
	root, err := session.StateRoot(cfg.Session.StorageDir)
	if err != nil {
		return fmt.Errorf("shadow: cannot resolve the session storage folder: %w", err)
	}
	gitDir, commonDir, err := ws.GitDirs()
	if err != nil {
		return fmt.Errorf("shadow: %w", err)
	}
	paths := []struct{ what, path string }{{"the data root", root}}
	if log := telemetry.DefaultPath(os.Getenv("XDG_STATE_HOME"), home); log != "" {
		paths = append(paths, struct{ what, path string }{"the debug log", log})
	}
	places := []struct {
		what, dir string
		// gitPlace is set for the two git directories, which are "" when the folder is
		// not a repository. The workspace is always checked: an empty root is an
		// error, not a skip.
		gitPlace bool
	}{
		{"the workspace", ws.CanonicalRoot, false},
		{"the git directory", gitDir, true},
		{"the common directory", commonDir, true},
	}
	for _, p := range paths {
		for _, place := range places {
			if place.gitPlace && place.dir == "" { // not a repository: no git directory
				continue
			}
			inside, err := dataRootInsideWorkspace(p.path, place.dir)
			if err != nil {
				return fmt.Errorf("shadow: cannot tell whether %s lies inside %s: %w", p.what, place.what, err)
			}
			if inside {
				return fmt.Errorf("shadow: %s (%s) lies inside %s; a shadow run writes its session and logs outside the repository", p.what, p.path, place.what)
			}
		}
	}
	return nil
}

// shadowFacts is what the observer keeps of a shadow run for the report.
type shadowFacts struct {
	// proposals are the patch_proposed events in the order they were sent.
	proposals []event.PatchProposed
	// refusedCommands, refusedPatches and refusedOther count the refusals tools made
	// before approval was asked (Approver.Refused), by kind: a command, a patch the
	// workspace refused, any other tool.
	refusedCommands, refusedPatches, refusedOther int
	// denied is the number of approval requests the policy denied (runOutcome.Denied).
	// In a shadow run only patches are asked about, so each is a denied patch.
	denied int
}

// countRefusal counts one refusal by the text the App reports: "command: ...",
// "patch: ..." or anything else (a tool). The caller holds the observer's mutex.
func (f *shadowFacts) countRefusal(reason string) {
	switch {
	case strings.HasPrefix(reason, "command: "):
		f.refusedCommands++
	case strings.HasPrefix(reason, "patch: "):
		f.refusedPatches++
	default:
		f.refusedOther++
	}
}

// proposalPaths is the one-line list of the paths of a proposal, a rename as
// "old -> new", cleaned for a terminal.
func proposalPaths(p event.PatchProposed) string {
	parts := make([]string, len(p.Paths))
	for i, path := range p.Paths {
		if i < len(p.OldPaths) && p.OldPaths[i] != "" {
			parts[i] = p.OldPaths[i] + " -> " + path
		} else {
			parts[i] = path
		}
	}
	return strings.Join(parts, ", ")
}

// reportDiffCap is the most diff text the plain report prints in all
// (session.MaxProposedDiffBytes, 256 KiB). A patch whose diff would pass it keeps
// its header and says the diff is in the session file.
const reportDiffCap = 256 << 10

// oneLine cleans s for a header line of the report: textsafe.Scrub, then each
// newline and tab becomes a space so the line stays one line.
func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\t", " ").Replace(textsafe.Scrub(s))
}

// plural returns "1 word" or "n words" ("n patches" for a word that ends in "ch").
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	if strings.HasSuffix(word, "ch") {
		word += "e"
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// fenceFor returns a code fence longer than any run of backticks in text, and at
// least three, so a diff that holds a fence cannot end the block early.
func fenceFor(text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	return strings.Repeat("`", max(3, longest+1))
}

// indent puts four spaces in front of every line of text.
func indent(text string) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, l := range lines {
		lines[i] = "    " + l
	}
	return strings.Join(lines, "\n")
}

// shadowReport renders the list of proposed patches that follows the model's text
// in plain mode (design note section 8). haveApprovalFile says whether --approve was
// given: with none and no proposals the report repeats the start notice's hint.
// recorded is App.ProposedCount, the proposals the run recorded in the session file
// and reported as proposed; the header gives it. The list holds what the observer
// saw on the event stream, and the stream can hold fewer: when the run falls back
// to cancelling the root (after a signal, or when the output stream fails, see
// run_driver.go) the outbox discards the lines still queued (review 5d, W1). When
// the stream saw fewer, the report says how many are in the session file and not
// listed here, and names no single cause for it. unconfirmed is App.UnconfirmedProposals, the
// proposals whose record failed after the session file may have been written; when
// it is not zero the report says the file may hold that many more patch_proposed
// lines than are listed.
//
// Every string of the report goes through textsafe.Scrub: a diff and a description
// are model text and standard output may be a terminal. Scrub turns CRLF into LF, so
// the printed diff is for reading; the exact bytes are in the session file. At most
// reportDiffCap bytes of diff are printed in all, measured on the scrubbed text that
// is printed; a diff that would pass it is left out whole, with a line saying so,
// because a diff cut in the middle would mislead.
func shadowReport(f shadowFacts, haveApprovalFile bool, recorded, unconfirmed int) string {
	// The App counts a proposal before it queues the stream line, so recorded is never
	// below what the stream carried; max keeps the header honest if a caller passes less.
	recorded = max(recorded, len(f.proposals))
	unlisted := recorded - len(f.proposals)
	var b strings.Builder
	b.WriteString("== kirsch shadow report ==\n")
	fmt.Fprintf(&b, "Shadow run: %s proposed, none applied. Refused: %s, %s, %s.\n",
		plural(recorded, "patch"),
		plural(f.refusedCommands, "command"),
		plural(f.denied+f.refusedPatches, "patch"),
		plural(f.refusedOther, "other tool call"))
	b.WriteString("Each patch was checked against the tree as it stood when it was proposed. The working tree and repository were not changed.\n")

	// Decide which diffs fit before the heading line is written, so it can say how
	// many do not. The cap is on what is printed, so it is measured on the scrubbed
	// text: Scrub can make a diff longer than the bytes in the session file (review
	// 5d, S2).
	shown := make([]bool, len(f.proposals))
	diffs := make([]string, len(f.proposals))
	budget, hidden := reportDiffCap, 0
	for i, p := range f.proposals {
		diffs[i] = textsafe.Scrub(p.Diff)
		if len(diffs[i]) <= budget {
			shown[i] = true
			budget -= len(diffs[i])
		} else {
			hidden++
		}
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "diffs of %s not shown (report cap %d KiB)\n", plural(hidden, "patch"), reportDiffCap>>10)
	}
	if unlisted > 0 {
		fmt.Fprintf(&b, "%s recorded in the session file but not listed here: the output stream did not carry them to the end of the run.\n",
			plural(unlisted, "patch"))
	}
	if unconfirmed > 0 {
		fmt.Fprintf(&b, "The session file may hold up to %s more than are listed here: a record failed after its line may have been written.\n",
			plural(unconfirmed, "patch_proposed line"))
	}

	if recorded == 0 {
		b.WriteString("\nno patch was proposed\n")
		if !haveApprovalFile {
			b.WriteString("no approval file: every patch is denied and none is proposed; pass --approve with a patches answer\n")
		}
	}

	for i, p := range f.proposals {
		b.WriteString("\n")
		writeProposal(&b, p, diffs[i], shown[i])
	}
	b.WriteString("== end of shadow report ==\n")
	return b.String()
}

// writeProposal writes one patch of the report: its header, description, notes and,
// when showDiff is set, the fenced diff. diff is p.Diff after textsafe.Scrub, which
// shadowReport has already made to measure it against the report cap.
func writeProposal(b *strings.Builder, p event.PatchProposed, diff string, showDiff bool) {
	files := make([]string, len(p.Paths))
	for i, path := range p.Paths {
		op := ""
		if i < len(p.Ops) {
			op = p.Ops[i]
		}
		name := oneLine(path)
		if i < len(p.OldPaths) && p.OldPaths[i] != "" {
			name = oneLine(p.OldPaths[i]) + " -> " + name
		}
		files[i] = name + " (" + oneLine(op) + ")"
	}
	fmt.Fprintf(b, "[%d] %s  +%d -%d", p.N, strings.Join(files, ", "), p.Added, p.Removed)
	if len(p.Overlaps) > 0 {
		fmt.Fprintf(b, "  overlaps [%s]", oneLine(strings.Join(p.Overlaps, ", ")))
	}
	b.WriteString("\n")
	if p.Description != "" {
		b.WriteString(indent(textsafe.Scrub(p.Description)) + "\n")
	}
	for _, m := range p.Moves {
		b.WriteString("    " + oneLine(m) + "\n")
	}
	if len(p.Overlaps) > 0 {
		fmt.Fprintf(b, "    checked against the unchanged tree; it may not apply after [%s]\n", oneLine(strings.Join(p.Overlaps, ", ")))
	}
	if !showDiff {
		fmt.Fprintf(b, "    (diff not shown here: %d bytes; the full diff is in the session file)\n", p.DiffBytes)
		return
	}
	fence := fenceFor(diff)
	b.WriteString("    " + fence + "diff\n")
	b.WriteString(indent(diff) + "\n")
	b.WriteString("    " + fence + "\n")
}
