package tui

import (
	"errors"
	"strings"
	"testing"
)

// patchesModel is a model wired the way cmd/kirsch wires /patches: info is what
// PatchLevels returns and applied records each level SetPatchLevel was asked for.
func patchesModel(info *PatchLevelsInfo, applied *[]string, err error) Model {
	m := newTestModel()
	m.PatchLevels = func() PatchLevelsInfo { return *info }
	m.SetPatchLevel = func(level string) error {
		*applied = append(*applied, level)
		if err == nil {
			info.Session = level
			info.Effective = level
		}
		return err
	}
	return m
}

// patchNotice returns the newest notice in the transcript, or "". Unlike
// lastNotice it does not fail when the newest item is not a notice.
func patchNotice(m Model) string {
	all := noticeTexts(m)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1]
}

// TestPatchesNoArgumentShowsSessionAndConfiguredLevels: entry point /patches
// typed into the composer. With no argument it shows the session level and the
// configured one and changes nothing.
func TestPatchesNoArgumentShowsSessionAndConfiguredLevels(t *testing.T) {
	var applied []string
	info := PatchLevelsInfo{Session: "all", Configured: "ask", Effective: "all"}
	m, _ := submitSlash(t, patchesModel(&info, &applied, nil), "/patches")
	got := patchNotice(m)
	if !strings.Contains(got, "patch level all") || !strings.Contains(got, "configured ask") {
		t.Errorf("notice = %q, want the session level and the configured level", got)
	}
	if len(applied) != 0 {
		t.Errorf("SetPatchLevel was called with %q for a bare /patches", applied)
	}
}

// TestPatchesNoArgumentNamesWhyTheLevelInForceDiffers: a stricter profile or a
// second instance holds the level at ask, and the answer says so.
func TestPatchesNoArgumentNamesWhyTheLevelInForceDiffers(t *testing.T) {
	var applied []string
	info := PatchLevelsInfo{Session: "files", Configured: "files", Effective: "ask", Reason: "another Kirsch holds the lock"}
	m, _ := submitSlash(t, patchesModel(&info, &applied, nil), "/patches")
	got := patchNotice(m)
	if !strings.Contains(got, "in force: ask") || !strings.Contains(got, "another Kirsch holds the lock") {
		t.Errorf("notice = %q, want the level in force and its reason", got)
	}
}

// TestPatchesArgumentSetsTheLevel: /patches edits reaches SetPatchLevel with the
// word as typed and shows the new level. The control is that no other call is
// made.
func TestPatchesArgumentSetsTheLevel(t *testing.T) {
	var applied []string
	info := PatchLevelsInfo{Session: "ask", Configured: "ask", Effective: "ask"}
	m, _ := submitSlash(t, patchesModel(&info, &applied, nil), "/patches edits")
	if len(applied) != 1 || applied[0] != "edits" {
		t.Fatalf("SetPatchLevel calls = %q, want [edits]", applied)
	}
	if got := patchNotice(m); !strings.Contains(got, "patch level edits") {
		t.Errorf("notice = %q, want the new level", got)
	}
}

// TestPatchesShowsTheAppsRefusal: an error from SetPatchLevel (a stricter
// profile, a turn running) is shown as its text, and the level is not changed.
func TestPatchesShowsTheAppsRefusal(t *testing.T) {
	var applied []string
	info := PatchLevelsInfo{Session: "ask", Configured: "ask", Effective: "ask"}
	m, _ := submitSlash(t, patchesModel(&info, &applied, errors.New("the agent profile is stricter")), "/patches all")
	if got := patchNotice(m); got != "the agent profile is stricter" {
		t.Errorf("notice = %q, want the refusal text", got)
	}
	if info.Session != "ask" {
		t.Errorf("session level = %q after a refusal, want ask", info.Session)
	}
}

// TestPatchesRefusesWhileBusy: a turn in progress means no change and no call.
func TestPatchesRefusesWhileBusy(t *testing.T) {
	var applied []string
	info := PatchLevelsInfo{Session: "ask", Configured: "ask", Effective: "ask"}
	m := patchesModel(&info, &applied, nil)
	// A running turn or compaction both set busy. runSlash is called directly, as
	// the agent command's busy test does, because Enter is not the path under test.
	for name, busy := range map[string]Busy{
		"turn":       {Active: true, Verb: "thinking"},
		"compaction": {Active: true, Verb: "compacting"},
	} {
		applied = nil
		m.busy = busy
		out, _ := m.runSlash("patches", "all", m.layout())
		got := out.(Model)
		if len(applied) != 0 {
			t.Errorf("%s: SetPatchLevel was called with %q while busy", name, applied)
		}
		if n := noticeTexts(got); len(n) != 1 || n[0] != patchesBusyNotice {
			t.Errorf("%s: notices = %q, want [%q]", name, n, patchesBusyNotice)
		}
	}
}

// TestPatchesWithTwoArgumentsShowsUsage: more than one word is not guessed at.
func TestPatchesWithTwoArgumentsShowsUsage(t *testing.T) {
	var applied []string
	info := PatchLevelsInfo{Session: "ask", Configured: "ask", Effective: "ask"}
	m, _ := submitSlash(t, patchesModel(&info, &applied, nil), "/patches all files")
	if len(applied) != 0 {
		t.Errorf("SetPatchLevel was called with %q for two arguments", applied)
	}
	if got := patchNotice(m); !strings.HasPrefix(got, "usage:") {
		t.Errorf("notice = %q, want a usage line", got)
	}
}

// TestPatchesWithoutWiringSaysSo: no route to the App is a notice, not a panic.
func TestPatchesWithoutWiringSaysSo(t *testing.T) {
	m, _ := submitSlash(t, newTestModel(), "/patches")
	if got := patchNotice(m); got != noPatchesNotice {
		t.Errorf("notice = %q, want %q", got, noPatchesNotice)
	}
}

// TestPatchesIsATabCompletion: /patches is a built-in command, so Tab completes
// "/pat" to it, and /help lists it.
func TestPatchesIsATabCompletion(t *testing.T) {
	if got, unique := completeSlash("pat"); !unique || got != "patches" {
		t.Errorf("completeSlash(\"pat\") = %q, %v; want patches, true", got, unique)
	}
	found := false
	for _, l := range helpLines() {
		if strings.Contains(l, "/patches") {
			found = true
		}
	}
	if !found {
		t.Error("/help does not list /patches")
	}
}

// TestPatchLevelChangedMsgShowsInTheStatusBarAboveAsk: the status bar names the
// level only above ask, and drops it again at ask.
func TestPatchLevelChangedMsgShowsInTheStatusBarAboveAsk(t *testing.T) {
	m := newTestModel()
	m = send(m, PatchLevelChangedMsg{Level: "all"})
	if !strings.Contains(m.View(), "patches all") {
		t.Errorf("status bar after /patches all has no \"patches all\":\n%s", m.View())
	}
	m = send(m, PatchLevelChangedMsg{Level: "ask"})
	if strings.Contains(m.View(), "patches ") {
		t.Errorf("status bar at ask still shows patches:\n%s", m.View())
	}
}

// TestStatusCommandShowsThePatchPart: /status carries the part the App filled in.
func TestStatusCommandShowsThePatchPart(t *testing.T) {
	m := newTestModel()
	m.StatusInfo = func() StatusInfoMsg { return StatusInfoMsg{Patches: "patches files"} }
	m, _ = submitSlash(t, m, "/status")
	if !strings.Contains(m.View(), "patches files") {
		t.Errorf("/status frame has no \"patches files\":\n%s", m.View())
	}
}
