package live

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// End is why the checks are no longer looked at.
type End int

const (
	Done End = iota
	TimedOut
	Interrupted
)

// Step is a command that a person may want to run next, and what for, such as
// Keep waiting.
type Step struct{ Command, Purpose string }

// Result is what became of a commit's checks. It stays on the terminal among
// the lines of the shell.
type Result struct {
	Commit
	End End
	// Passed is set when CI passed, which a workflow can do although a job failed.
	Passed bool
	// Reasons are those of the failed checks by their link.
	Reasons map[string]Reason
	Next    []Step
}

// Lines are r at a terminal. They are not cut to its width, so that a person can
// still read and copy all of them.
func (r Result) Lines(now time.Time, color bool) string {
	checks := sorted(r.Checks)
	lines := []string{r.verdict(checks)}
	names := namesOf(checks)
	for _, c := range checks {
		if !c.State.broken() {
			continue
		}
		line := states[c.State].style.Render(states[c.State].sign) + " " + failure(c, names, r.Reasons[c.Link])
		if d := c.took(now); d > 0 {
			line += faint.Render(" after " + duration(d))
		}
		lines = append(lines, "", line)
		lines = append(lines, indented(r.Reasons[c.Link])...)
	}
	unfinished := slices.DeleteFunc(slices.Clone(checks), func(c Check) bool { return c.State.finished() })
	if len(unfinished) > 0 {
		lines = append(lines, "")
	}
	if len(unfinished) > 2 {
		lines = append(lines, "Not finished: "+tally(unfinished))
	} else {
		for _, c := range unfinished {
			lines = append(lines, "Still "+states[c.State].word+": "+names[c])
		}
	}
	if len(r.Next) > 0 {
		lines = append(lines, "")
	}
	pad := 0
	for _, s := range r.Next {
		pad = max(pad, len(s.Purpose))
	}
	for _, s := range r.Next {
		lines = append(lines, faint.Render(s.Purpose+":")+strings.Repeat(" ", pad-len(s.Purpose)+2)+oneLine(s.Command))
	}
	text := strings.Join(lines, "\n") + "\n"
	if !color {
		return ansi.Strip(text)
	}
	return text
}

func (r Result) verdict(checks []Check) string {
	of := r.Subject + " at " + short(r.SHA)
	if r.SHA == "" {
		of = cmp.Or(r.Subject, "the pull request")
	}
	say := func(style lipgloss.Style, s string) string { return style.Bold(true).Render(s) }
	switch {
	case !r.Passed && r.Failed():
		return say(red, "CI failed") + " for " + of
	case r.End == Interrupted:
		return bold.Render("Stopped") + " before CI finished for " + of
	case r.End == TimedOut:
		return say(yellow, "Gave up") + " before CI finished for " + of
	case len(checks) == 0:
		return bold.Render("No CI") + " for " + of
	}
	var first, last time.Time
	for _, c := range checks {
		if !c.Started.IsZero() && (first.IsZero() || c.Started.Before(first)) {
			first = c.Started
		}
		if c.Ended.After(last) {
			last = c.Ended
		}
	}
	line := say(green, "CI passed") + " for " + of
	if last.After(first) && !first.IsZero() {
		line += " in " + duration(last.Sub(first))
	}
	return line + ": " + tally(checks)
}
