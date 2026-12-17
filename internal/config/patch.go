package config

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/djm56/kirsch/internal/policy"
)

// This file holds the four patch approval keys of plan amendment 115 (6) and
// amendment 119: policy.patch_approval, policy.patch_auto_paths,
// policy.patch_ask_paths and policy.patch_auto_max_lines, and the old
// policy.require_approval_for_patches that maps onto them. Like the tunable
// limits (limits.go) they are layered: the global file is read into PolicyConfig
// by mergeFile and recorded here, a project file is only recorded, and
// ResolveLimits, which the caller runs once it knows the trust state, applies the
// project's values by direction and trust.

// patchMaxLines is the one tunable number among the patch keys. It follows the
// rules of a limit (amendment 117) and is held apart from limitSpecs, which stay
// the fifteen of amendment 115 (3). Lower is tighter.
var patchMaxLines = limitSpec{key: "policy.patch_auto_max_lines", def: policy.DefaultPatchAutoMaxLines, min: 1, max: 10000, dir: lowerTighter}

// patchKeys are the four keys a project file may set besides the old alias,
// which projectPolicyKeys lists on its own.
var patchKeys = map[string]bool{
	"policy.patch_approval":       true,
	"policy.patch_auto_paths":     true,
	"policy.patch_ask_paths":      true,
	"policy.patch_auto_max_lines": true,
}

// patchValues are the four settings after one layer.
type patchValues struct {
	level    policy.PatchLevel
	auto     []string // empty means the whole workspace
	ask      []string // the user's entries; the built-in ones are added by the policy
	maxLines int
}

// patchProject holds what the project file set, checked but not applied.
type patchProject struct {
	levelSet, levelExplicit bool
	level                   policy.PatchLevel
	autoSet                 bool
	auto                    []string
	ask                     []string
	maxSet                  bool
	maxLines                int
}

// patchLayers is what Load keeps of each layer so ResolveLimits can rebuild the
// effective patch settings for either trust state.
type patchLayers struct {
	// loaded is true once Load has run. A Config built by hand has no layers, and
	// resolvePatch leaves it alone.
	loaded                  bool
	global                  patchValues
	project                 patchProject
	globalPath, projectPath string
}

// defaultPatchValues is the built-in layer.
func defaultPatchValues() patchValues {
	return patchValues{level: policy.PatchAsk, maxLines: policy.DefaultPatchAutoMaxLines}
}

// patchWarning builds a WarnPatchIgnored warning.
func patchWarning(path, key, format string, args ...any) Warning {
	return Warning{File: path, Key: key, Kind: WarnPatchIgnored, Msg: fmt.Sprintf(format, args...)}
}

// checkPatchGlobs keeps the usable entries of a patch glob list and returns a
// warning for each refused one, naming the key, the entry and the reason.
func checkPatchGlobs(entries []string, path, key string) (kept []string, warns []Warning) {
	kept, refused := policy.ParsePatchGlobs(entries)
	for _, r := range refused {
		warns = append(warns, patchWarning(path, key, "%s entry %q refused: %s", key, r.Entry, r.Reason))
	}
	return kept, warns
}

// notePatchGlobal checks the patch keys the global file set, after the file was
// decoded into cfg.Policy, and records the result as the global layer. A value
// that is not usable is put back to the built-in one (the layer below) with a
// warning naming the key. md says which keys the file set.
//
// The old require_approval_for_patches maps onto the level: true to ask, and
// false to ask as well, with a warning that names policy.patch_approval (operator
// decision Q1 of 2026-12-16). When policy.patch_approval is set too, it wins and
// the old key is not looked at.
func (c *Config) notePatchGlobal(md toml.MetaData, path string) []Warning {
	var warns []Warning
	v := defaultPatchValues()
	c.patch.globalPath = path
	pol := &c.Policy

	switch {
	case md.IsDefined("policy", "patch_approval"):
		if l, ok := policy.ParsePatchLevel(pol.PatchApproval); ok {
			v.level = l
		} else {
			warns = append(warns, patchWarning(path, "policy.patch_approval",
				"policy.patch_approval = %q is not one of ask, edits, files or all; ignored, %q is kept", pol.PatchApproval, "ask"))
		}
	case md.IsDefined("policy", "require_approval_for_patches"):
		v.level = policy.PatchAsk
		if !pol.RequireApprovalForPatches {
			warns = append(warns, patchWarning(path, "policy.require_approval_for_patches",
				"policy.require_approval_for_patches = false does not turn patch approval off, and never did: every patch still asks. "+
					"Set policy.patch_approval to \"edits\", \"files\" or \"all\" to approve patches automatically"))
		}
	}

	if md.IsDefined("policy", "patch_auto_paths") {
		kept, w := checkPatchGlobs(pol.PatchAutoPaths, path, "policy.patch_auto_paths")
		warns = append(warns, w...)
		if len(kept) == 0 {
			warns = append(warns, patchWarning(path, "policy.patch_auto_paths",
				"policy.patch_auto_paths holds no usable entry; ignored, the whole workspace is kept. To stop automatic approval set policy.patch_approval = \"ask\""))
		} else {
			v.auto = kept
		}
	}
	if md.IsDefined("policy", "patch_ask_paths") {
		kept, w := checkPatchGlobs(pol.PatchAskPaths, path, "policy.patch_ask_paths")
		warns = append(warns, w...)
		v.ask = kept
	}
	if md.IsDefined("policy", "patch_auto_max_lines") {
		if patchMaxLines.inRange(int64(pol.PatchAutoMaxLines)) {
			v.maxLines = pol.PatchAutoMaxLines
		} else {
			warns = append(warns, patchWarning(path, patchMaxLines.key,
				"%s = %d is outside the range %s; ignored, the built-in value %d is kept",
				patchMaxLines.key, pol.PatchAutoMaxLines, patchMaxLines.rangeText(), patchMaxLines.def))
		}
	}
	c.patch.global = v
	c.applyPatchValues(v)
	return warns
}

// applyPatchValues writes v into the effective fields of c.Policy.
func (c *Config) applyPatchValues(v patchValues) {
	c.Policy.PatchApproval = v.level.String()
	c.Policy.PatchAutoPaths = append([]string(nil), v.auto...)
	c.Policy.PatchAskPaths = append([]string(nil), v.ask...)
	c.Policy.PatchAutoMaxLines = v.maxLines
}

// mergeProjectPatchKey records one patch key of a project file in the project
// layer, after checking its type, its value and its range. Nothing is applied
// here: resolvePatch decides by direction and trust. handled is false when keyStr
// is none of the patch keys.
//
// The old require_approval_for_patches, true, is recorded as the level ask,
// which only tightens; policy.patch_approval in the same file wins over it
// whatever the order of the two. The old key's own handling (the boolean field)
// is in mergeProjectPolicyKey.
func mergeProjectPatchKey(cfg *Config, keyStr string, decoded map[string]any, path string) (warns []Warning, handled bool) {
	if !patchKeys[keyStr] {
		return nil, false
	}
	leaf := strings.TrimPrefix(keyStr, "policy.")
	var val any
	if table, ok := decoded["policy"].(map[string]any); ok {
		val = table[leaf]
	}
	p := &cfg.patch.project
	cfg.patch.projectPath = path
	switch keyStr {
	case "policy.patch_approval":
		s, ok := val.(string)
		l, valid := policy.ParsePatchLevel(s)
		if !ok || !valid {
			return []Warning{patchWarning(path, keyStr, "%s must be one of ask, edits, files or all; ignored", keyStr)}, true
		}
		p.levelSet, p.levelExplicit, p.level = true, true, l
	case "policy.patch_auto_paths":
		list, ok := toStringList(val)
		if !ok {
			return []Warning{patchWarning(path, keyStr, "%s must be a list of strings; ignored", keyStr)}, true
		}
		kept, w := checkPatchGlobs(list, path, keyStr)
		warns = append(warns, w...)
		if len(kept) == 0 {
			return append(warns, patchWarning(path, keyStr, "%s holds no usable entry; ignored", keyStr)), true
		}
		p.autoSet, p.auto = true, kept
	case "policy.patch_ask_paths":
		list, ok := toStringList(val)
		if !ok {
			return []Warning{patchWarning(path, keyStr, "%s must be a list of strings; ignored", keyStr)}, true
		}
		kept, w := checkPatchGlobs(list, path, keyStr)
		warns = append(warns, w...)
		p.ask = append(p.ask, kept...)
	case "policy.patch_auto_max_lines":
		n, ok := val.(int64)
		if !ok {
			return []Warning{patchWarning(path, keyStr, "%s must be a whole number; ignored", keyStr)}, true
		}
		if !patchMaxLines.inRange(n) {
			return []Warning{patchWarning(path, keyStr, "%s = %d is outside the range %s; ignored, the value from the layer below is kept",
				keyStr, n, patchMaxLines.rangeText())}, true
		}
		p.maxSet, p.maxLines = true, int(n)
	}
	return warns, true
}

// noteProjectPatchAlias records the old require_approval_for_patches = true of a
// project file as the project's level ask, unless policy.patch_approval was set
// in the same file, which wins.
func (c *Config) noteProjectPatchAlias() {
	p := &c.patch.project
	if !p.levelExplicit {
		p.levelSet, p.level = true, policy.PatchAsk
	}
}

// globCovers reports whether glob q, a glob of the layer below, certainly covers
// every path glob e can match, so that using e instead of q narrows the auto
// paths. It recognises three cases and treats every other as not covered, which
// makes a project list that needs trust out of anything it cannot prove narrower:
// e equals q; q is "**"; q ends in "/**" and e starts with q's directory and a
// "/" with no ".." in it (a glob under dir/**).
func globCovers(q, e string) bool {
	switch {
	case q == e, q == "**":
		return true
	case strings.HasSuffix(q, "/**"):
		dir := strings.TrimSuffix(q, "**")
		return strings.HasPrefix(e, dir) && !strings.Contains(e, "..")
	}
	return false
}

// narrowsAutoPaths reports whether every entry of project is covered by some
// entry of below; an empty below is the whole workspace and covers everything.
func narrowsAutoPaths(project, below []string) bool {
	if len(below) == 0 {
		return true
	}
	for _, e := range project {
		covered := false
		for _, q := range below {
			if globCovers(q, e) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// resolvePatch sets the effective patch settings in c.Policy from the layers
// Load kept, for the given trust state, and returns the warnings that depend on
// it. Direction, per key, for a project file:
//   - policy.patch_approval: a level at or below the layer below applies without
//     trust; a higher one only when trusted.
//   - policy.patch_ask_paths: always applies, added to the lower layer's entries
//     (it can only tighten).
//   - policy.patch_auto_paths: applies without trust only when it narrows the
//     lower list (narrowsAutoPaths); otherwise only when trusted.
//   - policy.patch_auto_max_lines: at or below the layer below applies; above it
//     only when trusted.
//
// A project value that does not apply gets a warning naming the key. It rebuilds
// every value from the kept layers, so calling it again gives the same answer
// for the same state. A Config that did not come from Load is left unchanged.
func (c *Config) resolvePatch(trusted bool) []Warning {
	l := &c.patch
	if !l.loaded {
		return nil
	}
	var warns []Warning
	v := patchValues{
		level:    l.global.level,
		auto:     append([]string(nil), l.global.auto...),
		ask:      append([]string(nil), l.global.ask...),
		maxLines: l.global.maxLines,
	}
	p := l.project
	needTrust := func(key, why string) {
		warns = append(warns, patchWarning(l.projectPath, key, "%s is not applied: %s; run kirsch trust", key, why))
	}
	if p.levelSet {
		if trusted || p.level <= v.level {
			v.level = p.level
		} else {
			needTrust("policy.patch_approval", fmt.Sprintf("a project file may lower the patch level without trust but raise it above %q only after trust", v.level))
		}
	}
	v.ask = append(v.ask, p.ask...)
	if p.autoSet {
		if trusted || narrowsAutoPaths(p.auto, v.auto) {
			v.auto = p.auto
		} else {
			needTrust("policy.patch_auto_paths", "a project file may narrow the auto-approval paths without trust but widen them only after trust")
		}
	}
	if p.maxSet {
		if trusted || p.maxLines <= v.maxLines {
			v.maxLines = p.maxLines
		} else {
			needTrust(patchMaxLines.key, fmt.Sprintf("a project file may lower it without trust but raise it above %d only after trust", v.maxLines))
		}
	}
	c.applyPatchValues(v)
	return warns
}
