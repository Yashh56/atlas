package cliutil

import (
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

type spinnerModel struct {
	spinner   spinner.Model
	message   string
	startTime time.Time
	done      bool
}

func (m spinnerModel) Init() tea.Cmd {
	return m.spinner.Tick
}

func (m spinnerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m, nil
	case spinnerUpdateMsg:
		m.message = string(msg)
		return m, nil
	case spinnerStopMsg:
		m.done = true
		return m, tea.Quit
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m spinnerModel) View() string {
	if m.done {
		return ""
	}
	elapsed := time.Since(m.startTime).Seconds()
	timeStr := StyleMuted.Render(fmt.Sprintf("(%.1fs)", elapsed))
	return fmt.Sprintf("%s %s %s", m.spinner.View(), StyleBody.Render(m.message), timeStr)
}

type spinnerUpdateMsg string
type spinnerStopMsg struct{}

// Spinner represents a CLI loader built on Bubble Tea.
type Spinner struct {
	prog     *tea.Program
	done     chan struct{}
	stopOnce sync.Once
	mu       sync.Mutex
	lastMsg  string
	plain    bool
}

// StartSpinner starts a loader with a message.
func StartSpinner(message string) *Spinner {
	isTTY := !NonInteractive && term.IsTerminal(int(os.Stdout.Fd()))
	if !isTTY {
		fmt.Printf("%s %s\n", IconArrow, message)
		return &Spinner{plain: true, lastMsg: message}
	}

	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = StylePrimary

	m := spinnerModel{
		spinner:   s,
		message:   message,
		startTime: time.Now(),
	}

	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithoutSignalHandler())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = p.Run()
	}()

	return &Spinner{prog: p, done: done, lastMsg: message}
}

// Stop stops the spinner and clears the line.
func (s *Spinner) Stop() {
	if s == nil {
		return
	}
	s.stopOnce.Do(func() {
		if s.plain || s.prog == nil {
			return
		}
		s.prog.Send(spinnerStopMsg{})
		<-s.done
	})
}

// UpdateMessage changes the spinner message.
func (s *Spinner) UpdateMessage(newMessage string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if newMessage == s.lastMsg {
		s.mu.Unlock()
		return
	}
	s.lastMsg = newMessage
	plain := s.plain || s.prog == nil
	prog := s.prog
	s.mu.Unlock()

	if plain {
		fmt.Printf("%s %s\n", IconArrow, newMessage)
		return
	}
	prog.Send(spinnerUpdateMsg(newMessage))
}
