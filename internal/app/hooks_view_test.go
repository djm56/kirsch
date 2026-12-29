package app

import (
	"reflect"
	"testing"

	"github.com/djm56/kirsch/internal/config"
	"github.com/djm56/kirsch/internal/hook"
)

// TestHookViewsListsConfiguredHooks: entry point App.HookViews. Each configured
// hook is listed in order with its event, its source and whether it is taken, and a
// configuration with no hook returns nil, which is the TUI's cue not to register
// /hooks (H18).
func TestHookViewsListsConfiguredHooks(t *testing.T) {
	e := newHKEnv(t, "ask", hkStartHook("a"), hkHook("b", hook.EventSessionEnd))
	want := []HookView{
		{Name: "a", Event: hook.EventSessionStart, Source: config.HookSourceGlobal, Taken: true},
		{Name: "b", Event: hook.EventSessionEnd, Source: config.HookSourceGlobal, Taken: true},
	}
	if got := e.HookViews(); !reflect.DeepEqual(got, want) {
		t.Errorf("HookViews = %+v, want %+v", got, want)
	}

	none := newHKEnv(t, "ask")
	if got := none.HookViews(); got != nil {
		t.Errorf("HookViews with no hook = %+v, want nil", got)
	}
}
