package tui

import (
	"io"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/djm56/kirsch/internal/event"
)

// recorderModel is a tea.Model that records every message it is given, so a test
// can read what the program received. The program itself handles tea.QuitMsg.
type recorderModel struct {
	mu   *sync.Mutex
	msgs *[]tea.Msg
}

func (m recorderModel) Init() tea.Cmd { return nil }

func (m recorderModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.mu.Lock()
	*m.msgs = append(*m.msgs, msg)
	m.mu.Unlock()
	return m, nil
}

func (m recorderModel) View() string { return "" }

// TestFrontendSendsToTheProgramAndCloseIsNil: a value passed to the frontend's
// Send reaches the program's Update as the same value, in order, and Close
// returns nil whatever has been sent. The frontend also satisfies event.Frontend
// and is not a headless one.
func TestFrontendSendsToTheProgramAndCloseIsNil(t *testing.T) {
	var mu sync.Mutex
	var got []tea.Msg
	p := tea.NewProgram(recorderModel{mu: &mu, msgs: &got}, tea.WithInput(nil), tea.WithOutput(io.Discard))

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.Run()
	}()

	fe := NewFrontend(p)
	if _, headless := fe.(event.HeadlessFrontend); headless {
		t.Error("the TUI's frontend must not be a HeadlessFrontend")
	}
	want := []any{event.Notice{Text: "one"}, NoticeMsg{Text: "two"}, event.TurnComplete{}}
	for _, m := range want {
		fe.Send(m)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := 0
		for _, m := range got {
			if _, isNotice := m.(event.Notice); isNotice {
				n++
			}
		}
		total := len(got)
		mu.Unlock()
		if n >= 2 && total >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the program received %d messages (%d notices), want the 3 sent", total, n)
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := fe.Close(); err != nil {
		t.Errorf("Close = %v, want nil", err)
	}

	p.Quit()
	<-done

	mu.Lock()
	defer mu.Unlock()
	var seen []any
	for _, m := range got {
		switch m.(type) {
		case event.Notice, event.TurnComplete:
			seen = append(seen, m)
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("the program saw %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Errorf("message %d = %#v, want %#v", i, seen[i], want[i])
		}
	}
}
