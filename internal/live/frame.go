package live

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The basic colors are those that a person has chosen for the terminal.
var (
	red    = lipgloss.NewStyle().Foreground(lipgloss.Red)
	green  = lipgloss.NewStyle().Foreground(lipgloss.Green)
	yellow = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	bold   = lipgloss.NewStyle().Bold(true)
	faint  = lipgloss.NewStyle().Faint(true)
)

// states are the sign and the word of each State. The signs differ in shape, so
// that nothing is told by color alone.
var states = [...]struct {
	sign, word string
	style      lipgloss.Style
}{
	Failed:    {"✗", "failed", red},
	Cancelled: {"✗", "cancelled", red},
	Running:   {"●", "running", yellow},
	Queued:    {"○", "queued", faint},
	Passed:    {"✓", "passed", green},
	Skipped:   {"-", "skipped", faint},
}

var beats = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// few is how many checks are listed one by one whatever their state. Of more,
// those that passed are only counted.
const few = 6

// frame is the screen as it is now: at most height lines, none as wide as the
// terminal.
func (m *model) frame() string {
	lines := []string{yellow.Render(beats[m.beat%len(beats)]) + " " + m.title()}
	lines = append(lines, m.notes()...)
	foot := faint.Render(m.foot())
	room := m.height - len(lines) - 1
	reason := m.reasons[m.chosen]
	switch {
	case m.open && reason != nil:
		lines = append(lines, m.reasonLines(reason, room)...)
	case reason != nil:
		rows := m.rows(max(room/2, 2))
		lines = append(append(lines, rows...), "")
		lines = append(lines, m.reasonLines(reason, room-len(rows)-1)...)
	default:
		lines = append(lines, m.rows(room)...)
	}
	lines = append(lines[:min(len(lines), max(m.height-1, 0))], foot)
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width-1, "…")
	}
	return strings.Join(lines, "\n")
}

func (m *model) title() string {
	if m.SHA == "" {
		return bold.Render("Asking GitHub")
	}
	title := bold.Render("CI of "+m.Subject) + " at " + short(m.SHA)
	if len(m.Checks) > few {
		n := count(m.Checks)
		if failed := len(m.failed()); failed > 0 {
			title += ", " + red.Render(fmt.Sprintf("%d failed", failed))
		}
		title += fmt.Sprintf(", %d of %d finished", len(m.Checks)-n[Running]-n[Queued], len(m.Checks))
	}
	return title
}

func (m *model) notes() []string {
	var notes []string
	if m.Before != "" {
		notes = append(notes, "A push replaced "+short(m.Before)+".")
	}
	switch {
	case m.Trouble != "":
		notes = append(notes, yellow.Render("GitHub does not answer: "+oneLine(m.Trouble)+". Trying again."))
	case m.SHA != "" && len(m.Checks) == 0:
		notes = append(notes, "No checks yet. They can take some seconds to appear.")
	case m.Settling:
		notes = append(notes, "All finished. Waiting a moment, since more checks may appear.")
	}
	return notes
}

// foot says how to stop first, since a narrow terminal cuts the rest.
func (m *model) foot() string {
	if !m.Deadline.IsZero() {
		return "Press q to stop waiting. Gives up in " + duration(m.Deadline.Sub(m.Now())) + "."
	}
	foot := "Press q to stop watching"
	switch failed := len(m.failed()); {
	case m.Reason == nil || failed == 0:
	case m.open:
		foot += ", up and down to scroll, Enter to go back"
	case failed == 1:
		foot += ", Enter to open the log"
	default:
		foot += ", up and down to choose, Enter to open the log"
	}
	return foot + "."
}

// rows are the checks in at most room lines. Those left out are counted.
func (m *model) rows(room int) []string {
	shown := m.Checks
	if len(shown) > few {
		shown = slices.DeleteFunc(slices.Clone(shown), func(c Check) bool { return c.State >= Passed })
	}
	if len(shown) > room || len(shown) < len(m.Checks) {
		shown = shown[:min(len(shown), max(room-1, 0))]
	}
	names := namesOf(m.Checks)
	now := m.Now()
	times := make([]string, len(shown))
	nameWidth, timeWidth := 0, 0
	for i, c := range shown {
		if d := c.took(now); d > 0 && c.State != Skipped {
			times[i] = duration(d)
		}
		if c.State == Queued {
			times[i] = strings.TrimSpace("queued " + times[i])
		}
		nameWidth = max(nameWidth, ansi.StringWidth(names[c]))
		timeWidth = max(timeWidth, len(times[i]))
	}
	choosing := m.Reason != nil && len(m.failed()) > 1
	margin := 0
	if choosing {
		margin = 2
	}
	nameWidth = min(nameWidth, max(m.width-1-margin-2-2-timeWidth, 8))
	rows := make([]string, 0, len(shown)+1)
	for i, c := range shown {
		name := ansi.Truncate(names[c], nameWidth, "…")
		row := states[c.State].style.Render(states[c.State].sign) + " " + name +
			strings.Repeat(" ", nameWidth-ansi.StringWidth(name)) + "  " + faint.Render(times[i])
		if choosing {
			mark := "  "
			if c.key() == m.chosen {
				mark = "> "
			}
			row = mark + row
		}
		rows = append(rows, strings.TrimRight(row, " "))
	}
	if rest := m.Checks[len(shown):]; len(rest) > 0 && room > 0 {
		rows = append(rows, strings.Repeat(" ", margin+2)+faint.Render("and "+tally(rest)))
	}
	return rows
}

func (m *model) reasonLines(r *Reason, room int) []string {
	at := slices.IndexFunc(m.Checks, func(c Check) bool { return c.key() == m.chosen })
	lines := []string{failure(m.Checks[at], namesOf(m.Checks), *r)}
	body := indented(*r)
	room = max(room-1, 0)
	from := max(len(body)-room, 0)
	if m.open {
		m.back = min(m.back, from)
		from -= m.back
	}
	return append(lines, body[from:min(from+room, len(body))]...)
}

// failure says how c ended, and in which steps.
func failure(c Check, names map[Check]string, r Reason) string {
	line := bold.Render(names[c]) + " " + states[c.State].word
	if len(r.Steps) > 0 {
		line += " in " + oneLine(strings.Join(r.Steps, ", "))
	}
	return line
}

func indented(r Reason) []string {
	lines := r.Log
	if len(lines) == 0 && r.Note != "" {
		lines = []string{r.Note}
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = "  " + oneLine(line)
	}
	return out
}

// namesOf are the names of checks, with that of the workflow only where the
// checks are of more than one.
func namesOf(checks []Check) map[Check]string {
	several := slices.ContainsFunc(checks, func(c Check) bool { return c.Workflow != checks[0].Workflow })
	names := map[Check]string{}
	for _, c := range checks {
		names[c] = oneLine(c.Name)
		if several && c.Workflow != "" {
			names[c] = oneLine(c.Workflow + " / " + c.Name)
		}
	}
	return names
}

func count(checks []Check) map[State]int {
	n := map[State]int{}
	for _, c := range checks {
		n[c.State]++
	}
	return n
}

// tally counts checks by state, such as "3 running, 31 passed".
func tally(checks []Check) string {
	n := count(checks)
	var parts []string
	for s := range Skipped + 1 {
		if n[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[s], states[s].word))
		}
	}
	return strings.Join(parts, ", ")
}

func short(sha string) string { return fmt.Sprintf("%.7s", sha) }

// duration is d to the second, such as 45s, 3m05s or 1h02m.
func duration(d time.Duration) string {
	s := int(max(d, 0).Round(time.Second).Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s/60%60)
}
