// Package prompt builds the Kirsch system prompt from two embedded templates:
// a static part that is the same for every repository and every day, and a
// dynamic part that carries the caller-supplied environment and project context.
// The caller sends them as two system blocks so a prompt cache can share the
// static one across repositories.
package prompt

import (
	_ "embed"
	"strings"
	"text/template"
)

// staticText is system_static.md: the role, tool-use, untrusted-input and
// final-report sections (1-4). It is not a template and takes no input.
//
//go:embed system_static.md
var staticText string

// dynamicTemplate is system_dynamic.md: the environment and project-context
// sections (5-6), rendered from Env and the project context.
//
//go:embed system_dynamic.md
var dynamicTemplate string

// Env carries environment data supplied by the caller. The agent tree does not
// gather this data itself; the app adapter wires it later.
type Env struct {
	// WorkspaceRoot is the absolute workspace root.
	WorkspaceRoot string
	// ProjectType is the detected project type, e.g. "go" or "unknown".
	ProjectType string
	// Branch is the current git branch, or "unknown" when not available.
	Branch string
	// Dirty is true when the working tree has uncommitted changes.
	Dirty bool
	// OS is the operating system name, e.g. "darwin", "linux", "windows".
	OS string
	// HasRG is true when ripgrep (rg) is available in PATH.
	HasRG bool
}

// dynamicData is the template input of the dynamic part.
type dynamicData struct {
	Env
	HasProjectContext bool
	ProjectContext    string
}

// Static returns the static part of the system prompt (sections 1-4). It takes
// no argument on purpose: nothing per-repository or per-day can reach it, so its
// bytes are identical on every call and in every workspace. That is what lets a
// prompt cache share it. The text has no trailing newline.
func Static() string {
	return strings.TrimRight(staticText, "\n")
}

// Dynamic returns the dynamic part of the system prompt: section 5 (the
// environment) and, when projectContext is not empty, section 6 (the project
// context, fenced and labelled untrusted). The same inputs always produce
// byte-identical output. The text has no trailing newline.
func Dynamic(env Env, projectContext string) string {
	data := dynamicData{
		Env:               env,
		HasProjectContext: projectContext != "",
		ProjectContext:    projectContext,
	}

	// system_dynamic.md is embedded and static; parse errors are build-time bugs.
	tmpl := template.Must(template.New("system_dynamic").Parse(dynamicTemplate))

	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		// Execution only fails for missing template values or I/O errors on the
		// builder; both are impossible here.
		panic("prompt: failed to execute embedded system_dynamic.md: " + err.Error())
	}
	return strings.TrimRight(b.String(), "\n")
}
