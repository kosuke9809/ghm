package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mattn/go-runewidth"

	"github.com/kosuke9809/ghm/internal/output"
)

// waitView is what a person waits for: a line on it, and one on each part.
type waitView struct {
	title string
	rows  []waitRow
}

// waitRow is what state a part is in, and which part it is.
type waitRow struct{ state, part string }

const (
	eraseBelow = "\r\x1b[J"
	// A line whose width the terminal sees otherwise than ghm still takes one row
	// when it cannot wrap.
	wrapOff = "\x1b[?7l"
	wrapOn  = "\x1b[?7h"
)

// waitScreen shows below what the terminal has already what a wait last saw,
// and how long it has taken, anew every second. Between two draws the cursor is
// where the first line begins, so the next one can erase the last without
// counting its rows, which a resize changes.
type waitScreen struct {
	Clock
	err      io.Writer
	size     func() (width, height int, ok bool)
	view     func() waitView
	started  time.Time
	deadline time.Time
	// trouble is why the last look failed, or "".
	trouble string
	drawn   bool
	color   bool
}

// Write writes to stderr above the screen, which the next draw puts back.
func (s *waitScreen) Write(p []byte) (int, error) {
	s.clear()
	return s.err.Write(p)
}

func (s *waitScreen) clear() {
	if s.drawn {
		_, _ = io.WriteString(output.Raw(s.err), eraseBelow)
		s.drawn = false
	}
}

// Sleep draws while it sleeps.
func (s *waitScreen) Sleep(ctx context.Context, d time.Duration) error {
	for end := s.Now().Add(d); ; {
		s.draw()
		left := end.Sub(s.Now())
		if left <= 0 {
			return ctx.Err()
		}
		if err := s.Clock.Sleep(ctx, min(left, time.Second)); err != nil {
			return err
		}
	}
}

func (s *waitScreen) draw() {
	width, height, ok := s.size()
	if !ok {
		return
	}
	v, now := s.view(), s.Now()
	last := fmt.Sprintf("Waited %s, giving up in %s. Press Ctrl+C to stop.", seconds(now.Sub(s.started)), seconds(s.deadline.Sub(now)))
	lines := []waitRow{{part: v.title}}
	// The title, the last line and the one that the cursor needs stay free.
	room := max(height-3, 1)
	if s.trouble != "" {
		lines = append(lines, waitRow{part: "  " + s.trouble + "; trying again"})
		room--
	}
	if hidden := len(v.rows) - room; hidden > 0 {
		v.rows = append(slices.Clone(v.rows[:max(room-1, 0)]), waitRow{part: fmt.Sprintf("and %d more", hidden+1)})
	}
	for _, row := range v.rows {
		lines = append(lines, waitRow{"  " + row.state, row.part})
	}
	lines = append(lines, waitRow{part: last})
	drawn := make([]string, len(lines))
	for i, line := range lines {
		text := runewidth.Truncate(output.OneLine(line.state+line.part), width-1, "…")
		if part, whole := strings.CutPrefix(text, line.state); s.color && whole {
			text = output.Paint(line.state) + part
		}
		drawn[i] = text
	}
	s.drawn = true
	_, _ = fmt.Fprintf(output.Raw(s.err), "%s%s%s%s\x1b[%dA\r", eraseBelow, wrapOff, strings.Join(drawn, "\n"), wrapOn, len(lines)-1)
}

func seconds(d time.Duration) string { return max(d, 0).Round(time.Second).String() }

// onScreen is poll that shows view on stderr meanwhile, when stderr is a
// terminal that can redraw.
func (a *app) onScreen(view func() waitView, listen listenFunc) poller {
	return func(ctx context.Context, timeout time.Duration, look lookFunc) error {
		return a.pollOnScreen(ctx, timeout, view, listen, look)
	}
}

func (a *app) pollOnScreen(ctx context.Context, timeout time.Duration, view func() waitView, listen listenFunc, look lookFunc) error {
	if a.io.ErrSize == nil {
		return poll(ctx, a.cfg.Clock, timeout, listen, look)
	}
	now := a.cfg.Clock.Now()
	s := &waitScreen{Clock: a.cfg.Clock, err: a.io.Err, size: a.io.ErrSize, color: a.io.ErrColor, view: view, started: now, deadline: now.Add(timeout)}
	a.io.Err = s
	defer func() { a.io.Err = s.err }()
	// Ctrl+C has to erase the screen before it ends ghm.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := poll(ctx, s, timeout, listen, func(ctx context.Context) (bool, time.Duration, error) {
		done, again, err := look(ctx)
		s.trouble = ""
		if err != nil {
			s.trouble = output.Text(err)
		}
		return done, again, err
	})
	s.clear()
	if errors.Is(ctx.Err(), context.Canceled) {
		return errInterrupted
	}
	return err
}

// view shows a wait for something of w's head commit, which what names.
func (w *headWatch) view(what, state string) waitView {
	if w.head == "" {
		return waitView{title: "Waiting for GitHub to answer"}
	}
	v := waitView{title: fmt.Sprintf("Waiting for %s of #%d at %.7s: %s", what, w.target.number, w.head, state)}
	checks := slices.Clone(w.seen.checks)
	// What there is still to wait for, or to fix, comes first.
	order := []string{"fail", "cancel", "pending", "pass", "skipping"}
	slices.SortStableFunc(checks, func(a, b ciCheck) int { return slices.Index(order, a.Bucket) - slices.Index(order, b.Bucket) })
	now := w.cfg.Clock.Now()
	for _, c := range checks {
		took := ""
		if !c.StartedAt.IsZero() {
			end := now
			if !c.CompletedAt.IsZero() {
				end = c.CompletedAt
			}
			took = seconds(end.Sub(c.StartedAt))
		}
		v.rows = append(v.rows, waitRow{fmt.Sprintf("%-8s", c.Bucket), fmt.Sprintf("  %7s  %s", took, c.fullName())})
	}
	return v
}
