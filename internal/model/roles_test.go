package model

import (
	"strings"
	"testing"
)

// TestRolesEndpoint: Roles.Endpoint for known roles with and without their own
// assignment, for roles it does not know, and for an empty Main. Each case
// states its expectation in the table or the assertion.
func TestRolesEndpoint(t *testing.T) {
	unset := Roles{Main: "m"}
	set := Roles{Main: "m", Compact: "c", Quick: "q"}
	for _, tc := range []struct {
		name  string
		roles Roles
		role  Role
		want  string
	}{
		{"main", set, RoleMain, "m"},
		{"compact unset", unset, RoleCompact, "m"},
		{"quick unset", unset, RoleQuick, "m"},
		{"compact set", set, RoleCompact, "c"},
		{"quick set", set, RoleQuick, "q"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.roles.Endpoint(tc.role)
			if err != nil || got != tc.want {
				t.Errorf("Endpoint(%q) = %q, %v; want %q", tc.role, got, err, tc.want)
			}
		})
	}
	if got, err := set.Endpoint(Role("bogus")); err == nil || got != "" || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("Endpoint(bogus) = %q, %v; want an error naming the role", got, err)
	}
	if _, err := set.Endpoint(Role("")); err == nil {
		t.Error("Endpoint of an empty role = nil error, want an error")
	}
	// An empty Main is returned as it is, with no error: Endpoint does not
	// check names. Resolve is where an empty name fails (TestResolve).
	if got, err := (Roles{}).Endpoint(RoleMain); got != "" || err != nil {
		t.Errorf("Roles{}.Endpoint(main) = %q, %v; want \"\", nil", got, err)
	}
}

// TestResolve: Resolve's result for each known role, and its behaviour on bad
// input and on the catalog argument. Each subtest names the case it covers.
func TestResolve(t *testing.T) {
	roles := Roles{Main: "a", Compact: "b"}
	models := map[string]string{"a": "claude-sonnet-5-5", "b": "minimax-m3"}
	emb := Embedded()

	for _, tc := range []struct {
		role         Role
		wantEndpoint string
		wantModel    string
	}{
		{RoleMain, "a", "claude-sonnet-5-5"},
		{RoleCompact, "b", "minimax-m3"},
		{RoleQuick, "a", "claude-sonnet-5-5"}, // unset: main
	} {
		t.Run(string(tc.role), func(t *testing.T) {
			got, err := Resolve(tc.role, roles, models, emb)
			if err != nil {
				t.Fatal(err)
			}
			if got.Endpoint != tc.wantEndpoint || got.Info.ID != tc.wantModel {
				t.Errorf("Resolve = {%q %q}, want {%q %q}", got.Endpoint, got.Info.ID, tc.wantEndpoint, tc.wantModel)
			}
			if want := emb.Lookup(tc.wantModel); got.Info.ContextWindow != want.ContextWindow {
				t.Errorf("window = %d, want %d", got.Info.ContextWindow, want.ContextWindow)
			}
		})
	}

	t.Run("missing endpoint", func(t *testing.T) {
		_, err := Resolve(RoleMain, Roles{Main: "ghost"}, models, emb)
		if err == nil || !strings.Contains(err.Error(), `"ghost"`) {
			t.Errorf("err = %v, want one naming ghost", err)
		}
	})
	t.Run("empty main", func(t *testing.T) {
		_, err := Resolve(RoleMain, Roles{}, models, emb)
		if err == nil || !strings.Contains(err.Error(), `endpoint "" does not exist`) {
			t.Errorf("err = %v, want one saying endpoint \"\" does not exist", err)
		}
	})
	t.Run("unknown role", func(t *testing.T) {
		if _, err := Resolve(Role("bogus"), roles, models, emb); err == nil || !strings.Contains(err.Error(), `"bogus"`) {
			t.Errorf("err = %v, want one naming the role bogus", err)
		}
	})
	t.Run("nil catalog uses embedded", func(t *testing.T) {
		got, err := Resolve(RoleMain, roles, models, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := emb.Lookup("claude-sonnet-5-5")
		if !want.Known {
			t.Fatal("control: the model is not in the embedded table")
		}
		if !got.Info.Known || got.Info.ContextWindow != want.ContextWindow {
			t.Errorf("nil catalog gave %+v, want the embedded row %+v", got.Info, want)
		}
	})
	t.Run("user row reaches Resolve", func(t *testing.T) {
		body := "[[model]]\nid = \"claude-sonnet-5-5\"\ncontext_window = 54321\nmax_output = 4321\npricing = \"flat\"\n"
		cat, err := Load(writeUserFile(t, body))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Resolve(RoleMain, roles, models, cat)
		if err != nil {
			t.Fatal(err)
		}
		if got.Info.ContextWindow != 54321 {
			t.Errorf("window = %d, want the user row's 54321", got.Info.ContextWindow)
		}
	})
}
