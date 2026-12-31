package tool

// The touched set of m8-d9 (design note section 2): the files that approved
// patches wrote in this process, with what each held before the first patch and a
// fingerprint of what it held after the last, so a commit can leave out any file
// that holds a change Kirsch did not make. This file is the record and the
// reads that fill it; the commit tool that consumes it is a later build step. The
// set is created in production by nothing yet: ApplyPatch.Touches is nil until
// the wiring step.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/djm56/kirsch/internal/patch"
	"github.com/djm56/kirsch/internal/pathkey"
	"github.com/djm56/kirsch/internal/textsafe"
	"github.com/djm56/kirsch/internal/workspace"
)

// Fingerprint values besides "f:<sha256>:<x|->" (a regular file).
const (
	// fpAbsent is the fingerprint of a path that does not exist.
	fpAbsent = "absent"
	// fpUnknown is the fingerprint of anything that cannot be vouched for: a
	// symbolic link, a directory, a device or pipe, a file over maxFingerprintBytes,
	// an unreadable file. An unknown fingerprint never matches anything.
	fpUnknown = "unknown"
	// maxFingerprintBytes is the largest file a fingerprint hashes (32 MiB).
	maxFingerprintBytes = 32 << 20
)

// Limits of Begin's git reads: the pathspecs of one call stay under what the
// commit itself accepts (design 3.2).
const (
	touchMaxPathspecs = 200
	touchMaxPathBytes = 64 << 10
	// touchAppliedTimeout bounds the fingerprint reads of Applied, which run on a
	// context that a cancelled turn does not stop.
	touchAppliedTimeout = 30 * time.Second
)

// Reasons an entry is left out of a commit that are decided inside this file. The
// reasons for a dirty or unknown Before and for a changed fingerprint are decided
// where the offer is built.
const (
	leftBetweenPatches = "changed between two patches (not by Kirsch)"
	leftWhileApplied   = "changed while the patch was applied (not by Kirsch)"
	// leftNotCheckedInTime is the reason when Begin's budget ran out before the file
	// could be fingerprinted: nothing is known to have changed, but nothing is
	// vouched for either (review 5a-2p S4).
	leftNotCheckedInTime = "could not be checked in time (it may not have changed)"
)

// baseState is what git said about a path before the first patch that touched it.
type baseState int

const (
	// baseClean: git listed no change for the path.
	baseClean baseState = iota
	// baseDirty: git listed an entry for it (modified, staged, untracked, unmerged,
	// intent-to-add).
	baseDirty
	// baseUnknown: it could not be asked, or the answer cannot be trusted (a
	// configured filter or hook, a workspace below the top level, a path inside a
	// submodule, a call that failed or ran out of time).
	baseUnknown
)

// touchEntry is one path of the set.
type touchEntry struct {
	// Path is the path as the patch wrote it, path.Clean'd, in slash form. It is the
	// key: entries are never keyed by pathkey.Key, which folds case and would merge
	// two different files into one.
	Path string
	// Before is the state taken before the first applied patch that touched it.
	Before baseState
	// After is the fingerprint after the last applied patch that touched it.
	After string
	// Left is "" or the reason this entry is left out of a commit. Once set it never
	// clears, not when the user reverts an edit and not when a later patch succeeds.
	Left string
	// Collision is set by snapshot and never stored: the reason this entry shares a
	// name, under pathkey.Key, with another entry.
	Collision string
}

// TouchSet is the record of the files approved patches changed in this process.
// One is created per App and shared by the tool that applies patches and the one
// that commits; it is safe for concurrent use, because a turn runs on one
// goroutine and /new and /undo run on another. It also carries the commitRunner
// that every git call of both goes through, so a test seam sees them in one list.
//
// Invariants: an entry is created only by PendingTouch.Applied, so a patch that
// failed or was rejected leaves none; an entry's Left only ever changes from empty
// to set; Before is never overwritten.
type TouchSet struct {
	runner *commitRunner

	mu      sync.Mutex
	entries map[string]*touchEntry
}

// NewTouchSet returns an empty set with a runner that has no test seam.
func NewTouchSet() *TouchSet {
	return &TouchSet{runner: &commitRunner{}, entries: make(map[string]*touchEntry)}
}

// patchRename is one rename of a patch, as Begin read it.
type patchRename struct {
	src, dst string
	// pure is set when the rename has no hunks: the source file itself is moved to
	// the target (apply.go commitRename), so its content is the target's.
	pure bool
}

// PendingTouch is a patch's paths as Begin read them, waiting for the patch to be
// written. Applied records them; a PendingTouch that is dropped records nothing.
type PendingTouch struct {
	set  *TouchSet
	root string
	// paths is every path of the patch, cleaned, each once: the target of a change
	// and, for a rename, its source.
	paths []string
	// before is the state read for each path not yet in the set.
	before map[string]baseState
	// renames lists the renames of the patch.
	renames []patchRename
	// srcFP is, for each pure rename's source, its fingerprint taken in Begin.
	srcFP map[string]string
	done  bool
}

// cleanTouchPath is the key form of a patch path: slash form, path.Clean'd.
func cleanTouchPath(p string) string {
	return path.Clean(filepath.ToSlash(p))
}

// Begin reads what each path of the patch holds now, as the patch is about to be
// written (design 2.2, 2.4). changes are the patch's original, workspace-relative
// changes. It makes no refusal of its own: it always returns a PendingTouch.
//
// For a path already in the set it fingerprints the file and, when that differs
// from the stored After (or cannot be told), sets the entry's Left: the file
// changed between two patches. That is the one write Begin makes to the set; it
// only shrinks what a commit offers, so it stands even when the patch that follows
// fails. For every pure rename it also fingerprints the source, for Applied.
//
// The whole of Begin, the fingerprint reads above and the git calls below, runs
// under one budget: 10 seconds a call and 20 in all. A git call that outlives its
// budget is interrupted and killed one second later (commitBeginWaitDelay), so
// Begin returns within 21 seconds whatever git does; a fingerprint read that finds
// the budget spent records unknown, which leaves the path out of a commit. A patch
// therefore never waits on a hung git for longer than that.
//
// For a path not yet in the set it asks git, in this order and
// stopping at the first step that does not pass, which marks every such path
// baseUnknown and runs no further call: the configuration check, rev-parse
// --show-prefix (a workspace below the top level), an ls-files --stage read of the
// paths' ancestor folders (a path below a gitlink is unknown, with no status call
// for it), and one status call. A workspace that is not a git repository, a patch
// of more than 200 paths and a call that fails or runs out of time all leave the
// paths unknown. ctx is the turn's context.
func (s *TouchSet) Begin(ctx context.Context, ws *workspace.Workspace, changes []patch.FileChange) *PendingTouch {
	p := &PendingTouch{set: s, before: make(map[string]baseState), srcFP: make(map[string]string)}
	if ws != nil {
		p.root = ws.Root
	}
	seen := make(map[string]bool)
	add := func(rel string) string {
		c := cleanTouchPath(rel)
		if !seen[c] {
			seen[c] = true
			p.paths = append(p.paths, c)
		}
		return c
	}
	for _, ch := range changes {
		dst := add(ch.Path)
		if ch.OldPath != "" {
			src := add(ch.OldPath)
			if ch.Op == patch.OpRename {
				p.renames = append(p.renames, patchRename{src: src, dst: dst, pure: len(ch.Hunks) == 0})
			}
		}
	}

	// Paths already in the set, and the fingerprint of every path whose state now
	// is needed: those, and the source of each pure rename.
	stored := s.afterOf(p.paths)
	need := make(map[string]bool)
	for q, entry := range stored {
		if entry.left == "" {
			need[q] = true
		}
	}
	for _, rn := range p.renames {
		if rn.pure {
			need[rn.src] = true
		}
	}
	// One budget covers the fingerprint reads and the git calls below, so Begin as a
	// whole returns within the total limit plus the kill delay (design 2.2).
	callLimit, totalLimit, wait := s.runner.beginLimits()
	bctx, cancel := context.WithTimeout(ctx, totalLimit)
	defer cancel()
	stepErr := s.runner.stepErr("begin-fingerprint")
	now := make(map[string]string, len(need))
	outOfTime := make(map[string]bool)
	for _, q := range p.paths { // in patch order, so a cancelled ctx stops at a stable point
		if !need[q] {
			continue
		}
		if stepErr != nil || bctx.Err() != nil {
			// Out of budget: not vouched for, but not known to have changed either, so
			// it gets its own reason. touchFingerprint alone would still answer "absent"
			// for a missing path, which needs no read.
			now[q] = fpUnknown
			outOfTime[q] = true
			continue
		}
		now[q] = touchFingerprint(bctx, filepath.Join(p.root, filepath.FromSlash(q)))
	}
	for q, entry := range stored {
		if fp, ok := now[q]; ok && (fp == fpUnknown || fp != entry.after) {
			if outOfTime[q] {
				s.leave(q, leftNotCheckedInTime)
			} else {
				s.leave(q, leftBetweenPatches)
			}
		}
	}
	for _, rn := range p.renames {
		if rn.pure {
			p.srcFP[rn.src] = now[rn.src]
		}
	}

	var fresh []string
	for _, q := range p.paths {
		if _, in := stored[q]; !in {
			fresh = append(fresh, q)
		}
	}
	p.readBefore(bctx, ws, fresh, callLimit, wait)
	return p
}

// storedEntry is the part of an entry Begin compares against.
type storedEntry struct {
	after, left string
}

// afterOf returns the stored After and Left of each of paths that is in the set.
func (s *TouchSet) afterOf(paths []string) map[string]storedEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]storedEntry)
	for _, p := range paths {
		if e := s.entries[p]; e != nil {
			out[p] = storedEntry{after: e.After, left: e.Left}
		}
	}
	return out
}

// leave sets the Left of an existing entry, when it has none. The first reason an
// entry gets is the one kept.
func (s *TouchSet) leave(path, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[path]; e != nil && e.Left == "" {
		e.Left = reason
	}
}

// readBefore fills p.before for the paths not yet in the set, as Begin's comment
// describes. Every path ends in the map: a step that cannot pass marks all of
// them unknown. bctx is Begin's budget context (its total limit already running),
// each git call gets callLimit of it, and a call past its limit is killed wait
// after it is interrupted.
func (p *PendingTouch) readBefore(bctx context.Context, ws *workspace.Workspace, fresh []string, callLimit, wait time.Duration) {
	if len(fresh) == 0 {
		return
	}
	unknownAll := func(paths []string) {
		for _, q := range paths {
			p.before[q] = baseUnknown
		}
	}
	if ws == nil || !ws.IsGit {
		unknownAll(fresh)
		return
	}
	bytesOf := func(paths []string) int {
		n := 0
		for _, q := range paths {
			n += len(q) + 1
		}
		return n
	}
	if len(fresh) > touchMaxPathspecs || bytesOf(fresh) > touchMaxPathBytes {
		unknownAll(fresh)
		return
	}

	r := p.set.runner
	// call runs one git call under its own slice of the budget. pre, when set, runs
	// after that budget has started and before git does (the seam's begin-status).
	call := func(pre func() error, sub string, args ...string) (string, error) {
		cctx, ccancel := context.WithTimeout(bctx, callLimit)
		defer ccancel()
		if pre != nil {
			if err := pre(); err != nil {
				return "", err
			}
		}
		return r.commitGitWait(cctx, ws.Root, wait, sub, args...)
	}

	if err := func() error {
		cctx, ccancel := context.WithTimeout(bctx, callLimit)
		defer ccancel()
		return r.checkConfigWait(cctx, ws.Root, wait)
	}(); err != nil {
		unknownAll(fresh)
		return
	}
	prefix, err := call(nil, "rev-parse", "--show-prefix")
	if err != nil || strings.TrimSpace(prefix) != "" {
		unknownAll(fresh)
		return
	}

	// A path below a gitlink, or a gitlink itself, is unknown with no status call
	// for it: a submodule has its own configuration and attributes, which no check
	// here read. The read names the ancestor folders and the paths themselves, since a
	// path that is itself a gitlink shows in no ancestor's listing.
	specs := gitlinkSpecs(fresh)
	if bytesOf(specs) > touchMaxPathBytes {
		unknownAll(fresh)
		return
	}
	out, err := call(nil, "ls-files", append([]string{"--stage", "-z", "--"}, specs...)...)
	if err != nil {
		unknownAll(fresh)
		return
	}
	links := gitlinksIn(out)
	var remaining []string
	for _, q := range fresh {
		if insideAny(q, links) {
			p.before[q] = baseUnknown
		} else {
			remaining = append(remaining, q)
		}
	}
	if len(remaining) == 0 {
		return
	}

	out, err = call(func() error { return r.stepErr("begin-status") },
		"status", append(slices.Clone(commitStatusPrefix), remaining...)...)
	if err != nil {
		unknownAll(remaining)
		return
	}
	dirty, ok := statusDirty(out, remaining)
	if !ok {
		unknownAll(remaining)
		return
	}
	for _, q := range remaining {
		if dirty[q] {
			p.before[q] = baseDirty
		} else {
			p.before[q] = baseClean
		}
	}
}

// gitlinkSpecs returns the pathspecs of the ls-files read that finds gitlinks: each
// distinct ancestor folder of paths and each path itself, sorted. For "a/b/c.go"
// that is "a", "a/b" and "a/b/c.go". The ancestors show a gitlink above a path; the
// path itself is added because a path that is a gitlink shows in no ancestor's
// listing (review 5a-2 S2). Begin and the commit's offer share this read.
func gitlinkSpecs(paths []string) []string {
	set := make(map[string]bool)
	for _, q := range paths {
		set[q] = true
		for dir := path.Dir(q); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
			set[dir] = true
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// gitlinksIn returns the paths of the gitlink entries (mode 160000) in the output
// of `git ls-files --stage -z`: records "<mode> <oid> <stage>\t<path>" ended by NUL.
func gitlinksIn(out string) []string {
	var links []string
	for _, rec := range strings.Split(out, "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		if !ok {
			continue
		}
		if fields := strings.Fields(meta); len(fields) > 0 && fields[0] == "160000" {
			links = append(links, name)
		}
	}
	return links
}

// insideAny reports whether q is one of links or below one of them.
func insideAny(q string, links []string) bool {
	for _, l := range links {
		if q == l || strings.HasPrefix(q, l+"/") {
			return true
		}
	}
	return false
}

// statusDirty reads the output of `git status --porcelain=v1 -z --no-renames` over
// the queried paths and returns the set of queried paths that have any entry. An
// entry belongs to the queried path it equals, or is below, or (failing that) shares
// a pathkey.Key with, which counts as an entry for it: git may spell a path
// differently from the patch on a case-insensitive disk, and an entry is only ever a
// reason to leave a path out. ok is false when an entry matches no queried path or
// is malformed, so the caller marks every path unknown rather than guess.
func statusDirty(out string, queried []string) (dirty map[string]bool, ok bool) {
	dirty = make(map[string]bool)
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		if len(rec) < 4 || rec[2] != ' ' {
			return nil, false
		}
		name := rec[3:]
		matched := false
		for _, q := range queried {
			if name == q || strings.HasPrefix(name, q+"/") {
				dirty[q] = true
				matched = true
			}
		}
		if !matched {
			key := pathkey.Key(name)
			for _, q := range queried {
				if pathkey.Key(q) == key {
					dirty[q] = true
					matched = true
				}
			}
		}
		if !matched {
			return nil, false
		}
	}
	return dirty, true
}

// Applied records the patch's paths in the set (design 2.2, 2.4). Call it right
// after the patch's Commit returned nil, so each After fingerprint is taken as
// close to the write as possible and before any hook can run. It runs no git call.
//
// For a path not yet in the set it creates the entry with the Before that Begin
// read (unknown when Begin read none); for one already in it, only After changes.
// Then, for each pure rename, the target's new fingerprint is compared with the
// source fingerprint Begin took: the source file was moved, so a difference means
// something changed it between Begin and the move, and the target is left out with
// leftWhileApplied. And for every rename, the target is left out when its source
// entry is not clean or is itself left out: the target holds the source's content,
// and its own Before is clean only because the path was absent.
//
// The fingerprint reads run under a context a cancelled turn does not stop (a
// turn can be cancelled while Commit runs) with a 30 second limit; a read that
// fails records unknown, which leaves the path out of a commit. Calling Applied
// twice, or on a nil PendingTouch, does nothing the second time.
func (p *PendingTouch) Applied(ctx context.Context) {
	if p == nil || p.done {
		return
	}
	p.done = true
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), touchAppliedTimeout)
	defer cancel()
	after := make(map[string]string, len(p.paths))
	for _, q := range p.paths {
		after[q] = touchFingerprint(actx, filepath.Join(p.root, filepath.FromSlash(q)))
	}

	s := p.set
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range p.paths {
		e := s.entries[q]
		if e == nil {
			before, ok := p.before[q]
			if !ok {
				before = baseUnknown
			}
			e = &touchEntry{Path: q, Before: before}
			s.entries[q] = e
		}
		e.After = after[q]
	}
	leaveLocked := func(q, reason string) {
		if e := s.entries[q]; e != nil && e.Left == "" {
			e.Left = reason
		}
	}
	for _, rn := range p.renames {
		if rn.pure {
			if src := p.srcFP[rn.src]; src == fpUnknown || after[rn.dst] != src {
				leaveLocked(rn.dst, leftWhileApplied)
			}
		}
		if se := s.entries[rn.src]; se != nil && (se.Before != baseClean || se.Left != "") {
			leaveLocked(rn.dst, "renamed from "+textsafe.SanitizeSingleLine(rn.src)+", which had changes Kirsch did not make")
		}
	}
}

// Forget removes every entry whose pathkey.Key equals the key of one of paths. It
// is the one operation that folds case: removing more entries only shrinks what a
// commit offers.
func (s *TouchSet) Forget(paths []string) {
	keys := make(map[string]bool, len(paths))
	for _, p := range paths {
		keys[pathkey.Key(cleanTouchPath(p))] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.entries {
		if keys[pathkey.Key(name)] {
			delete(s.entries, name)
		}
	}
}

// Reset empties the set (/new).
func (s *TouchSet) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = make(map[string]*touchEntry)
}

// snapshot returns a copy of the entries, sorted by path. It also computes, and
// does not store, each entry's Collision: entries that share a pathkey.Key are
// all marked, naming the first other member of the group, so two paths that a file
// system may treat as one file are never committed on a guess. It is unexported
// because it returns the unexported touchEntry (review 5a-2 S4); only this package
// reads the set.
func (s *TouchSet) snapshot() []touchEntry {
	s.mu.Lock()
	out := make([]touchEntry, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, *e)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	groups := make(map[string][]int)
	for i, e := range out {
		k := pathkey.Key(e.Path)
		groups[k] = append(groups[k], i)
	}
	for _, idx := range groups {
		if len(idx) < 2 {
			continue
		}
		for _, i := range idx {
			other := out[idx[0]].Path
			if idx[0] == i {
				other = out[idx[1]].Path
			}
			out[i].Collision = fmt.Sprintf("shares a name with %s (a file system may treat them as one file)", textsafe.SanitizeSingleLine(other))
		}
	}
	return out
}

// ctxReader fails reads once ctx is done, so a long hash can be stopped. It is a
// copy of the one in internal/app/checkpoint.go, which this package cannot import.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

// Read implements io.Reader.
func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// touchFingerprint returns what the file at abs holds: "f:<sha256>:<x|->" for a
// regular file (its content and its executable bit), fpAbsent for a missing path,
// and fpUnknown for anything else or anything that cannot be read in full: a
// symbolic link, a directory, a pipe or device, a file over maxFingerprintBytes,
// a file that changed identity while it was opened, a read that failed or ran out
// of context.
//
// It follows the safe open of m8-d6 (saveCopy and hashRegular in
// internal/app/checkpoint.go, which this package cannot import): Lstat first, then
// open with O_NONBLOCK so a pipe or device is never waited on, then Stat the opened
// file and require it to be regular and the same file Lstat saw. It writes nothing.
func touchFingerprint(ctx context.Context, abs string) string {
	info, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fpAbsent
	case err != nil:
		return fpUnknown
	case !info.Mode().IsRegular() || info.Size() > maxFingerprintBytes:
		return fpUnknown
	}
	f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NONBLOCK, 0) // #nosec G304 -- abs is the workspace root joined with a patch path that apply_patch resolved
	if err != nil {
		return fpUnknown
	}
	defer func() { _ = f.Close() }() // read-only: a close error loses nothing
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return fpUnknown
	}
	h := sha256.New()
	// One byte more than the cap, so a file that grew past it while it was read is
	// seen as too large and not hashed as if it were whole.
	n, err := io.Copy(h, io.LimitReader(ctxReader{ctx: ctx, r: f}, maxFingerprintBytes+1))
	if err != nil || n > maxFingerprintBytes {
		return fpUnknown
	}
	xbit := "-"
	if opened.Mode().Perm()&0o111 != 0 {
		xbit = "x"
	}
	return "f:" + hex.EncodeToString(h.Sum(nil)) + ":" + xbit
}
