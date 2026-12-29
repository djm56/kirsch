package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// frontend is the TUI's event.Frontend: it hands every value to the Bubble Tea
// program, which routes it to Model.Update.
type frontend struct {
	p *tea.Program
}

// NewFrontend returns the event.Frontend that delivers to p, for App.Attach.
//
// It is not a headless frontend and does not keep the headless shutdown contract
// (event.Frontend): its Send is tea.Program.Send, which blocks once the program
// has stopped reading, as it always did, and App.Close's bounded wait is what
// keeps that from hanging the process. The TUI never calls App.CloseFrontend, so
// Close does nothing and returns nil: the program's own lifetime ends the session.
func NewFrontend(p *tea.Program) event.Frontend {
	return &frontend{p: p}
}

// Send delivers msg to the program.
func (f *frontend) Send(msg any) { f.p.Send(msg) }

// Close does nothing: the Bubble Tea program owns the TUI's lifetime.
func (f *frontend) Close() error { return nil }
