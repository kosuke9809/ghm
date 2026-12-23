// Package live shows a person the checks of a commit while they run, and what
// became of them.
package live

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/kosuke9809/ghm/internal/output"
)

// State is how far a check is. What a person has to act on or wait for comes
// first, and so do its rows.
type State int

const (
	Failed State = iota
	Cancelled
	Running
	Queued
	Passed
	Skipped
)

func (s State) broken() bool   { return s == Failed || s == Cancelled }
func (s State) finished() bool { return s != Running && s != Queued }

type Check struct {
	Workflow, Name, Link string
	State                State
	// Started is when a queued check was created, and Ended zero until the end.
	Started, Ended time.Time
}

// key tells c from the other checks, whatever its state. A commit status can
// lack a link.
func (c Check) key() string { return c.Link + " " + c.Workflow + " / " + c.Name }

// took is how long c has run by now, or waited to, and 0 when that is unknown.
func (c Check) took(now time.Time) time.Duration {
	if c.State.finished() {
		now = c.Ended
	}
	if c.Started.IsZero() || now.Before(c.Started) {
		return 0
	}
	return now.Sub(c.Started)
}

// Commit is what GitHub last said about the checks of one commit.
type Commit struct {
	// Subject is whose commit it is, such as #7 or run 12.
	Subject, SHA string
	Checks       []Check
}

// Finished reports whether no check of c runs or waits any more.
func (c Commit) Finished() bool {
	return !slices.ContainsFunc(c.Checks, func(c Check) bool { return !c.State.finished() })
}

// Failed reports whether a check of c failed or was cancelled.
func (c Commit) Failed() bool {
	return slices.ContainsFunc(c.Checks, func(c Check) bool { return c.State.broken() })
}

// Look is a Commit, and what else a person should know while it is on screen.
type Look struct {
	Commit
	// Before is the commit that a push replaced, or "".
	Before string
	// Settling is set while every check has finished but more may appear.
	Settling bool
	// Trouble is why GitHub could not be asked again, or "".
	Trouble string
}

// Reason is why a check failed: its failed steps, and the lines of its log that
// say so, or else a note on why there are none.
type Reason struct {
	Steps, Log []string
	Note       string
}

// ErrInterrupted is what Run ends with when the person stops it.
var ErrInterrupted = errors.New("interrupted")

// Screen takes the terminal over, and gives it back as it was. It draws on the
// alternate screen, because a terminal that rewraps lines when its window
// narrows leaves copies of anything redrawn between the lines of a shell.
type Screen struct {
	Out   io.Writer
	Color bool
	Now   func() time.Time
	// Deadline is when the wait gives up, or zero.
	Deadline time.Time
	// Reason reads why a check failed, to show while others still run. Nil shows
	// no reasons.
	Reason func(context.Context, Check) Reason
}

// Run shows what watch tells it until watch returns, and returns its error.
func (s Screen) Run(ctx context.Context, watch func(ctx context.Context, show func(Look)) error) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	m := &model{Screen: s, ctx: ctx, stop: stop, reasons: map[string]*Reason{}}
	opts := []tea.ProgramOption{tea.WithOutput(s.Out), tea.WithoutSignalHandler()}
	if !s.Color {
		opts = append(opts, tea.WithColorProfile(colorprofile.Ascii))
	}
	p := tea.NewProgram(m, opts...)
	ended := make(chan error, 1)
	go func() {
		err := watch(ctx, func(l Look) { p.Send(l) })
		// Quit, unlike Interrupt, draws the last view, so every end is the same.
		p.Quit()
		ended <- err
	}()
	_, broken := p.Run()
	if broken != nil {
		stop()
	}
	err := <-ended
	switch {
	case broken != nil:
		return broken
	case ctx.Err() != nil:
		return ErrInterrupted
	}
	return err
}

type model struct {
	Screen
	Look
	ctx           context.Context
	stop          func()
	width, height int
	beat          int
	// chosen is the key of the failed check whose reason shows.
	chosen  string
	reasons map[string]*Reason
	// open is set while the reason has the whole screen, and back is how many
	// lines it is scrolled up from its end, which mostly says why.
	open bool
	back int
}

type (
	beatMsg   struct{}
	reasonMsg struct {
		key    string
		reason Reason
	}
)

// beatEvery moves the sign of life. At 40 checks that takes 400 bytes a second.
const beatEvery = 100 * time.Millisecond

func nextBeat() tea.Cmd {
	return tea.Tick(beatEvery, func(time.Time) tea.Msg { return beatMsg{} })
}

func (m *model) Init() tea.Cmd { return nextBeat() }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case beatMsg:
		m.beat++
		return m, nextBeat()
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case Look:
		m.look(msg)
		return m, m.readReasons()
	case reasonMsg:
		m.reasons[msg.key] = &msg.reason
	case tea.KeyPressMsg:
		return m, m.press(msg.String())
	}
	return m, nil
}

func (m *model) look(l Look) {
	if l.Trouble != "" {
		// What was there before the trouble is still the best there is.
		m.Trouble = l.Trouble
		return
	}
	l.Checks = sorted(l.Checks)
	m.Look = l
	failed := m.failed()
	if !slices.ContainsFunc(failed, func(c Check) bool { return c.key() == m.chosen }) {
		m.chosen, m.open = "", false
		if len(failed) > 0 {
			m.chosen = failed[0].key()
		}
	}
}

func sorted(checks []Check) []Check {
	checks = slices.Clone(checks)
	slices.SortStableFunc(checks, func(a, b Check) int { return cmp.Compare(a.State, b.State) })
	return checks
}

func (m *model) failed() []Check {
	return slices.DeleteFunc(slices.Clone(m.Checks), func(c Check) bool { return !c.State.broken() })
}

func (m *model) readReasons() tea.Cmd {
	if m.Reason == nil {
		return nil
	}
	var reads []tea.Cmd
	for _, c := range m.failed() {
		if m.reasons[c.key()] == nil {
			m.reasons[c.key()] = &Reason{Note: "Reading the log"}
			reads = append(reads, func() tea.Msg { return reasonMsg{c.key(), m.Reason(m.ctx, c)} })
		}
	}
	return tea.Batch(reads...)
}

func (m *model) press(key string) tea.Cmd {
	switch key {
	case "ctrl+c", "q":
		m.stop()
	case "ctrl+z":
		return tea.Suspend
	case "enter":
		m.open, m.back = !m.open && m.chosen != "", 0
	case "esc":
		m.open = false
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	}
	return nil
}

func (m *model) move(by int) {
	if m.open {
		m.back = max(m.back-by, 0)
		return
	}
	failed := m.failed()
	at := slices.IndexFunc(failed, func(c Check) bool { return c.key() == m.chosen }) + by
	if at >= 0 && at < len(failed) {
		m.chosen = failed[at].key()
	}
}

func (m *model) View() tea.View {
	if m.width == 0 || m.height == 0 {
		return tea.View{}
	}
	v := tea.NewView(m.frame())
	v.AltScreen = true
	return v
}

// oneLine is text that others wrote, on one line and with nothing in it that a
// terminal would obey.
func oneLine(s string) string { return output.OneLine(output.Visible(s)) }
