package issues

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/kosuke9809/ghm/internal/output"
)

var (
	green  = lipgloss.NewStyle().Foreground(lipgloss.Green)
	yellow = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	bold   = lipgloss.NewStyle().Bold(true)
	faint  = lipgloss.NewStyle().Faint(true)
)

var beats = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// widest is how long a line of prose gets on a wide terminal.
const widest = 100

func (m *model) View() tea.View {
	if m.width == 0 || m.height == 0 {
		return tea.View{}
	}
	head := m.listHead()
	if m.open {
		head = m.issueHead()
	}
	panel, text := m.panel()
	foot := m.foot()
	room := max(m.height-len(head)-len(panel)-len(foot), 0)
	var middle []string
	if m.open {
		middle = m.issueLines(room)
	} else {
		middle = m.listLines(room)
	}
	lines := append(head, middle...)
	for len(lines) < len(head)+room {
		lines = append(lines, "")
	}
	text += len(lines)
	lines = append(append(lines, panel...), foot...)
	// Of too little height the end is what matters.
	over := max(len(lines)-m.height, 0)
	lines = lines[over:]
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width-1, "…")
	}
	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	if m.act != nil && m.act.step == writing && text >= over {
		// The real cursor, because an input method draws at it.
		_, x, y := m.text.lines(m.measure()-2, m.textRoom())
		v.Cursor = tea.NewCursor(x+2, text+y-over)
	}
	return v
}

// layOut fits what scrolls to the terminal and to what is on it.
func (m *model) layOut() {
	if m.width == 0 {
		return
	}
	if m.open {
		m.compose()
		m.top = max(min(m.top, len(m.body.lines)-m.bodyRoom()), 1)
	}
	if m.keys && m.height < 12 {
		m.keys = false
	}
}

// textRoom is how many rows the comment gets. What is above it stays readable.
func (m *model) textRoom() int {
	if m.act.step == writing {
		return max(m.height/2-2-len(m.warnings()), 2)
	}
	return max(m.height/4, 2)
}

func (m *model) measure() int { return max(min(m.width-1, widest), 10) }

func (m *model) wrap(s, indent string) []string {
	lines := strings.Split(ansi.Wrap(s, m.measure()-len(indent), ""), "\n")
	for i := range lines {
		lines[i] = indent + lines[i]
	}
	return lines
}

func (m *model) listRoom() int {
	panel, _ := m.panel()
	return max(m.height-len(m.listHead())-len(panel)-len(m.foot()), 1)
}

// bodyRoom is how many lines of an issue show, without the heading above them.
func (m *model) bodyRoom() int {
	panel, _ := m.panel()
	return max(m.height-len(m.issueHead())-len(panel)-1-len(m.foot()), 1)
}

func (m *model) listHead() []string {
	rows := m.shown()
	title := bold.Render(m.Title)
	if len(rows) > 0 {
		title += fmt.Sprintf(", %d of %d", at(rows, m.chosen)+1, len(rows))
	}
	if m.listing {
		title = m.sign() + " " + title
	}
	head := []string{title}
	if m.filtering || m.filter != "" {
		line := "Only with: " + m.filter
		if m.filtering {
			line += "_"
		}
		head = append(head, line)
	}
	return head
}

func (m *model) listLines(room int) []string {
	rows := m.shown()
	switch {
	case len(m.rows) == 0:
		return []string{"", "None any more."}
	case len(rows) == 0:
		return []string{"", "None of the " + plural(len(m.rows), "issue") + " has that in its number, title, author or labels."}
	}
	const comments, updated, labels = 8, 13, 24
	width := m.width - 1
	number := 5
	for _, r := range rows {
		number = max(number, len(fmt.Sprint("#", r.Number)))
	}
	title := width - 2 - number - 2
	line := func(mark, n, t, l, c, u string) string {
		s := mark + pad(n, number) + "  " + pad(t, title)
		if width >= 115 {
			s += "  " + pad(l, labels)
		}
		if width >= 80 {
			s += "  " + fmt.Sprintf("%*s", comments, c)
		}
		if width >= 55 {
			s += "  " + pad(u, updated)
		}
		return strings.TrimRight(s, " ")
	}
	if width >= 115 {
		title -= labels + 2
	}
	if width >= 80 {
		title -= comments + 2
	}
	if width >= 55 {
		title -= updated + 2
	}
	lines := []string{faint.Render(line("  ", "ISSUE", "TITLE", "LABELS", "COMMENTS", "UPDATED"))}
	room = max(room-1, 1)
	here := at(rows, m.chosen)
	m.from = max(min(m.from, here, len(rows)-room), here-room+1, 0)
	for _, r := range rows[m.from:min(m.from+room, len(rows))] {
		name := oneLine(r.Title)
		if r.State != "OPEN" {
			name = "✓ closed  " + name
		}
		if m.Drafts.Get(r.Number) != "" {
			name = "+ draft  " + name
		}
		count := ""
		if r.CommentCount > 0 {
			count = fmt.Sprint(r.CommentCount)
		}
		mark := "  "
		if r.Number == m.chosen {
			mark = "> "
		}
		row := line(mark, fmt.Sprint("#", r.Number), name, oneLine(strings.Join(r.Labels, ", ")), count, ago(m.Now(), r.UpdatedAt))
		if r.Number == m.chosen {
			row = bold.Render(row)
		}
		lines = append(lines, row)
	}
	return lines
}

func (m *model) issueHead() []string {
	i := m.issue()
	if i == nil {
		i = &Issue{Number: m.chosen}
		if row := at(m.rows, m.chosen); row >= 0 {
			i = &m.rows[row]
		}
	}
	title := m.wrap(fmt.Sprintf("#%d %s", i.Number, oneLine(i.Title)), "")
	if len(title) > 2 {
		title = []string{title[0], ansi.Truncate(title[1], m.measure()-1, "") + "…"}
	}
	for n := range title {
		title[n] = bold.Render(title[n])
	}
	state := green.Render("○ open")
	if i.State != "OPEN" {
		state = "✓ " + ended(i)
	}
	about := []string{state, plural(i.CommentCount, "comment")}
	if rows := m.shown(); at(rows, m.chosen) >= 0 {
		about = append(about, fmt.Sprintf("%d of %d", at(rows, m.chosen)+1, len(rows)))
	}
	if len(i.Labels) > 0 {
		about = append(about, oneLine(strings.Join(i.Labels, ", ")))
	}
	if len(i.Assignees) > 0 {
		about = append(about, "assigned to "+oneLine(strings.Join(i.Assignees, ", ")))
	}
	return append(title, strings.Join(about, "  "), "")
}

// body is an issue as lines, with a heading above its text and each comment.
type body struct {
	lines []string
	heads []int
	of    *Issue
	width int
	fresh int
}

// section is the one that the line at top belongs to.
func (b body) section(top int) int {
	n, found := slices.BinarySearch(b.heads, top)
	if found {
		return max(n-1, 0)
	}
	return n - 1
}

var heading = regexp.MustCompile(`^ {0,3}#{1,6} `)

var fenceOrNote = regexp.MustCompile("(?ms)^ *```.*?^ *```|^<!--.*?-->\\s*")

// shownOnGitHub is Markdown without its HTML comments, which GitHub does not
// show either. Bots leave long ones. Those in code stay.
func shownOnGitHub(s string) string {
	return fenceOrNote.ReplaceAllStringFunc(s, func(part string) string {
		if strings.HasPrefix(part, "<!--") {
			return ""
		}
		return part
	})
}

func (m *model) compose() {
	r := m.reads[m.chosen]
	if r == nil || r.issue == nil {
		m.body = body{}
		return
	}
	i := r.issue
	if m.body.of == i && m.body.width == m.width && m.body.fresh == r.fresh {
		return
	}
	b := body{of: i, width: m.width, fresh: r.fresh}
	add := func(head, text, empty string) {
		if len(b.lines) > 0 {
			b.lines = append(b.lines, "")
		}
		b.heads = append(b.heads, len(b.lines))
		b.lines = append(b.lines, bold.Render(head))
		text = strings.Trim(shownOnGitHub(clean(text)), "\n")
		if strings.TrimSpace(text) == "" {
			b.lines = append(b.lines, "  "+faint.Render(empty))
			return
		}
		for line := range strings.SplitSeq(text, "\n") {
			for _, part := range m.wrap(strings.TrimRight(line, " "), "  ") {
				switch {
				case heading.MatchString(line):
					part = bold.Render(part)
				case strings.HasPrefix(line, ">"):
					part = faint.Render(part)
				}
				b.lines = append(b.lines, part)
			}
		}
	}
	add(fmt.Sprintf("Opened by %s %s", oneLine(i.Author), ago(m.Now(), i.CreatedAt)), i.Body, "No description.")
	earlier := i.CommentCount - len(i.Comments)
	if earlier > 0 {
		b.lines = append(b.lines, "", "  "+faint.Render(plural(earlier, "earlier comment")+" on "+oneLine(i.URL)))
	}
	for n, c := range i.Comments {
		head := fmt.Sprintf("Comment %d of %d by %s, %s", earlier+n+1, i.CommentCount, oneLine(c.Author), ago(m.Now(), c.CreatedAt))
		if r.fresh >= 0 && n >= r.fresh {
			head = "New: " + head
		}
		add(head, c.Body, "No text.")
	}
	m.body = b
}

// issueLines are the heading of what shows, and as much of it as fits.
func (m *model) issueLines(room int) []string {
	r := m.reads[m.chosen]
	if r == nil || r.issue == nil {
		if r != nil && r.pending == 0 {
			return m.wrap("Could not read this issue: "+oneLine(r.trouble)+". Press r to try again.", "")
		}
		return []string{m.sign() + " Reading the issue"}
	}
	from := min(m.top, len(m.body.lines))
	to := min(from+max(room-1, 0), len(m.body.lines))
	head := m.body.lines[m.body.heads[m.body.section(m.top)]]
	if below := len(m.body.lines) - to; below > 0 {
		more := fmt.Sprintf("  %d more below", below)
		head = ansi.Truncate(head, max(m.width-1-len(more), 10), "…") + faint.Render(more)
	}
	return append([]string{head}, m.body.lines[from:to]...)
}

func (m *model) sign() string { return yellow.Render(beats[m.beat%len(beats)]) }

func (m *model) warnings() (lines []string) {
	for _, w := range m.act.warn {
		if m.act.step == writing || m.act.step == asking {
			for _, line := range m.wrap("! "+oneLine(w), "") {
				lines = append(lines, yellow.Render(line))
			}
		}
	}
	return lines
}

// panel is what is going on, above the last line, and where the text being
// written starts in it.
func (m *model) panel() (lines []string, text int) {
	a := m.act
	switch {
	case m.keys:
		return append([]string{""}, m.allKeys()...), 0
	case a == nil && m.note.text == "":
		return nil, 0
	case a == nil && m.note.good:
		lines = m.wrap("✓ "+oneLine(m.note.text), "")
		lines[0] = green.Render("✓") + strings.TrimPrefix(lines[0], "✓")
		return append([]string{""}, lines...), 0
	case a == nil:
		lines = m.wrap("! "+oneLine(m.note.text), "")
		for i := range lines {
			lines[i] = yellow.Render(lines[i])
		}
		return append([]string{""}, lines...), 0
	}
	lines = []string{""}
	if a.comment {
		lines = append(lines, bold.Render(fmt.Sprintf("Your comment on #%d", m.chosen)))
		text = len(lines)
		rows, _, _ := m.text.lines(m.measure()-2, m.textRoom())
		for _, row := range rows {
			lines = append(lines, "  "+row)
		}
	}
	lines = append(lines, m.warnings()...)
	if a.comment && a.step != writing && m.height >= 20 {
		lines = append(lines, "")
	}
	switch a.step {
	case checking:
		lines = append(lines, m.sign()+" Looking how the issue is now")
	case sending:
		lines = append(lines, m.sign()+" Sending")
	case verifying:
		lines = append(lines, m.sign()+" That failed. Looking whether GitHub did it all the same")
	case asking:
		ask := fmt.Sprintf("Close #%d?", m.chosen)
		switch {
		case a.comment:
			ask = fmt.Sprintf("Post this on #%d as %s? Those who follow it get mail.", m.chosen, oneLine(m.issue().Viewer))
		case a.options[1].reason == reopen:
			ask = fmt.Sprintf("Reopen #%d?", m.chosen)
		}
		for _, line := range m.wrap(ask, "") {
			lines = append(lines, bold.Render(line))
		}
		for i, o := range a.options {
			if i == a.pick {
				lines = append(lines, bold.Render("> "+o.label))
			} else {
				lines = append(lines, "  "+o.label)
			}
		}
	}
	return lines, text
}

// foot names the keys that do something now, as many as fit on two lines.
func (m *model) foot() []string {
	var keys []string
	i := m.issue()
	switch a := m.act; {
	case a != nil && a.step == writing:
		keys = []string{"Ctrl+S post", "Esc keep for later", "PgUp PgDn read on", "Ctrl+O open in editor"}
	case a != nil && a.step == asking:
		keys = []string{"Up Down choose", "Enter do it", "Esc back"}
	case a != nil && a.step == checking:
		keys = []string{"Esc back"}
	case a != nil:
		keys = []string{"Ctrl+C quit without knowing how it went"}
	case m.filtering:
		keys = []string{"Type to narrow down", "Enter done", "Esc all"}
	case m.keys:
		keys = []string{"Esc close this"}
	case m.open && i == nil:
		keys = []string{"q quit", "Esc list", "r read again", "n p next, previous", "? keys"}
	case m.open:
		x := "x close"
		if i.State != "OPEN" {
			x = "x reopen"
		}
		keys = []string{"q quit", "Esc list", "c comment", x, "n p next, previous", "Tab next comment", "Space page", "? keys"}
	default:
		keys = []string{"q quit", "Enter read", "Up Down choose", "/ narrow down", "r list again", "? keys"}
	}
	// Those that do not fit on two lines are under "? keys", which stays.
	for {
		lines := []string{keys[0]}
		for _, k := range keys[1:] {
			if last := len(lines) - 1; len(lines[last])+2+len(k) < m.width {
				lines[last] += "  " + k
			} else {
				lines = append(lines, k)
			}
		}
		last := len(keys) - 1
		if len(lines) <= 2 || last == 0 {
			for i := range lines {
				lines[i] = faint.Render(lines[i])
			}
			return lines
		}
		if keys[last] == "? keys" {
			last--
		}
		keys = slices.Delete(keys, last, last+1)
	}
}

func (m *model) allKeys() []string {
	if m.open {
		return []string{
			"Up Down     line          Space b  page",
			"Tab         next comment, Shift+Tab back",
			"g G         start, end",
			"n p         next, previous issue",
			"c           comment       x  close, reopen",
			"r           read again",
			"Esc         list          q  quit",
		}
	}
	return []string{
		"Up Down     choose        Space b  page",
		"g G         first, last",
		"Enter       read the issue",
		"/           narrow down,  Esc  all",
		"r           list again    q  quit",
	}
}

func pad(s string, width int) string {
	s = ansi.Truncate(s, width, "…")
	return s + strings.Repeat(" ", max(width-ansi.StringWidth(s), 0))
}

func ago(now, t time.Time) string { return output.Ago(now, t) }

// clean is text that others wrote, with nothing in it that a terminal would obey.
func clean(s string) string {
	return strings.ReplaceAll(output.Visible(strings.ReplaceAll(s, "\r\n", "\n")), "\t", "    ")
}

func oneLine(s string) string { return output.OneLine(output.Visible(s)) }
