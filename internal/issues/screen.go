package issues

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/kosuke9809/ghm/internal/output"
)

// ErrInterrupted is what Run ends with on Ctrl+C or a signal.
var ErrInterrupted = errors.New("interrupted")

// Screen takes the terminal over until the person quits.
type Screen struct {
	GitHub
	Out   io.Writer
	Color bool
	Now   func() time.Time
	// Title is what the list is of, such as "Open issues in o/r".
	Title  string
	Drafts Drafts
}

// Run shows list, which must not be empty. It returns what a person should still
// know once the screen is gone: a line for each thing done, and unsent comments.
func (s Screen) Run(ctx context.Context, list []Issue) ([]string, error) {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	m := newModel(ctx, s, list)
	m.stop = stop
	opts := []tea.ProgramOption{tea.WithOutput(s.Out), tea.WithoutSignalHandler()}
	if !s.Color {
		opts = append(opts, tea.WithColorProfile(colorprofile.Ascii))
	}
	p := tea.NewProgram(m, opts...)
	defer context.AfterFunc(ctx, p.Quit)()
	_, err := p.Run()
	if err == nil && ctx.Err() != nil {
		err = ErrInterrupted
	}
	return m.leftover(), err
}

type model struct {
	Screen
	ctx           context.Context
	stop          func()
	width, height int
	beat          int
	beating       bool

	rows    []Issue
	listing bool
	filter  string
	// filtering is set while keys go to the filter.
	filtering bool
	// chosen is the number of the issue that the list marks, or that is open.
	chosen int
	from   int

	open  bool
	reads map[int]*read
	// top is the first line of the open issue under its heading.
	top  int
	seq  int
	body body

	act  *action
	text editor
	keys bool
	// note is how the last thing went.
	note  note
	done  []string
	mine  map[int]bool // issues whose draft was touched here
	saved error        // why drafts could not be saved
}

type note struct {
	good bool
	text string
}

// read is what is known of one whole issue.
type read struct {
	issue *Issue
	at    time.Time
	// applied is the call that issue is from. Older answers are dropped.
	applied int
	pending int
	trouble string
	// fresh is the first comment that came in since the issue was first shown.
	fresh int
}

type (
	beatMsg struct{}
	listMsg struct {
		rows []Issue
		err  error
	}
	readMsg struct {
		number, seq int
		issue       Issue
		err         error
		// then is the step that waits for this answer, if any.
		then *action
	}
	wroteMsg struct {
		act *action
		err error
	}
	editedMsg struct{ err error }
)

func newModel(ctx context.Context, s Screen, list []Issue) *model {
	m := &model{Screen: s, ctx: ctx, stop: func() {}, rows: list, reads: map[int]*read{}, mine: map[int]bool{}}
	if len(list) > 0 {
		m.chosen = list[0].Number
	}
	return m
}

func (m *model) Init() tea.Cmd { return nil }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case beatMsg:
		m.beat++
		m.beating = false
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case listMsg:
		m.listed(msg)
	case readMsg:
		cmd = m.wasRead(msg)
	case wroteMsg:
		cmd = m.wrote(msg)
	case editedMsg:
		m.edited(msg.err)
	case tea.PasteMsg:
		if m.filtering {
			m.setFilter(m.filter + msg.Content)
		} else if m.act != nil && m.act.step == writing {
			was := m.text.text()
			m.text.insert(msg.Content)
			m.typed(m.text.text() != was)
		}
	case tea.KeyPressMsg:
		cmd = m.press(msg)
	}
	m.layOut()
	if m.busy() && !m.beating {
		m.beating = true
		cmd = tea.Batch(cmd, tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg { return beatMsg{} }))
	}
	return m, cmd
}

// busy reports whether a sign of life has to move.
func (m *model) busy() bool {
	r := m.reads[m.chosen]
	return m.listing || m.act.waiting() || m.open && r != nil && r.pending > 0
}

func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "ctrl+c":
		m.stop()
		return tea.Quit
	case "ctrl+z":
		return tea.Suspend
	}
	switch {
	case m.act != nil:
		return m.pressAct(key, msg)
	case m.filtering:
		m.pressFilter(key, msg.Text)
		return nil
	case key == "q":
		return tea.Quit
	case key == "?":
		m.keys = !m.keys
		return nil
	case m.keys && key == "esc":
		m.keys = false
		return nil
	case m.open:
		return m.pressIssue(key)
	}
	return m.pressList(key)
}

func (m *model) pressList(key string) tea.Cmd {
	switch key {
	case "enter":
		return m.show(0)
	case "/":
		m.filtering = true
	case "esc":
		m.setFilter("")
	case "r":
		if !m.listing {
			m.listing, m.note = true, note{}
			return func() tea.Msg {
				rows, err := m.List(m.ctx)
				return listMsg{rows, err}
			}
		}
	default:
		m.move(steps(key, m.listRoom(), len(m.rows)))
	}
	return nil
}

func (m *model) pressFilter(key, text string) {
	switch key {
	case "enter":
		m.filtering = false
	case "esc":
		m.filtering = false
		m.setFilter("")
	case "backspace":
		if r := []rune(m.filter); len(r) > 0 {
			m.setFilter(string(r[:len(r)-1]))
		}
	default:
		if text != "" {
			m.setFilter(m.filter + text)
			return
		}
		m.move(steps(key, m.listRoom(), len(m.rows)))
	}
}

func (m *model) pressIssue(key string) tea.Cmd {
	switch key {
	case "esc", "backspace":
		m.open, m.note = false, note{}
		m.setFilter(m.filter)
	case "n":
		return m.show(1)
	case "p":
		return m.show(-1)
	case "r":
		m.note = note{}
		return m.read(m.chosen, nil)
	case "tab":
		m.jump(1)
	case "shift+tab":
		m.jump(-1)
	case "c", "x":
		return m.begin(key)
	default:
		m.top += steps(key, m.bodyRoom(), len(m.body.lines))
	}
	return nil
}

// steps is how far key moves in something of all lines, a page of which shows.
func steps(key string, page, all int) int {
	switch key {
	case "up", "k":
		return -1
	case "down", "j":
		return 1
	case "pgup", "b":
		return -max(page-1, 1)
	case "pgdown", "space", "f":
		return max(page-1, 1)
	case "home", "g":
		return -all
	case "end", "G":
		return all
	}
	return 0
}

// shown are the rows that the filter lets through.
func (m *model) shown() []Issue {
	if m.filter == "" {
		return m.rows
	}
	words := strings.Fields(strings.ToLower(m.filter))
	return slices.DeleteFunc(slices.Clone(m.rows), func(i Issue) bool {
		in := strings.ToLower(fmt.Sprintf("#%d %s %s %s", i.Number, i.Title, i.Author, strings.Join(i.Labels, " ")))
		return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(in, w) })
	})
}

func at(rows []Issue, number int) int {
	return slices.IndexFunc(rows, func(i Issue) bool { return i.Number == number })
}

func (m *model) move(by int) {
	if rows := m.shown(); len(rows) > 0 {
		m.chosen = rows[min(max(at(rows, m.chosen)+by, 0), len(rows)-1)].Number
	}
}

func (m *model) setFilter(s string) {
	m.filter = oneLine(s)
	if rows := m.shown(); !m.open && at(rows, m.chosen) < 0 && len(rows) > 0 {
		m.chosen = rows[0].Number
	}
}

func (m *model) listed(msg listMsg) {
	m.listing = false
	if msg.err != nil {
		m.note = note{text: "Could not read the list again: " + msg.err.Error() + ". This is the one from before."}
		return
	}
	was := max(at(m.rows, m.chosen), 0)
	if m.open && at(msg.rows, m.chosen) < 0 && len(m.rows) > 0 {
		// The open issue keeps its place, though it is no longer one of them.
		msg.rows = slices.Insert(msg.rows, min(was, len(msg.rows)), m.rows[was])
	}
	m.rows = msg.rows
	for _, r := range m.reads {
		r.at = time.Time{}
	}
	if at(m.rows, m.chosen) < 0 && len(m.rows) > 0 {
		m.chosen = m.rows[min(was, len(m.rows)-1)].Number
	}
	m.setFilter(m.filter)
}

// show opens the issue that is by rows from the chosen one, and reads the next
// one ahead.
func (m *model) show(by int) tea.Cmd {
	rows := m.shown()
	if len(rows) == 0 {
		return nil
	}
	i := at(rows, m.chosen) + by
	if i < 0 || i >= len(rows) {
		m.note = note{text: "There is no other issue that way."}
		return nil
	}
	m.chosen, m.open, m.top, m.note, m.keys = rows[i].Number, true, 0, note{}, false
	cmd := m.ahead(m.chosen)
	if i+1 < len(rows) {
		cmd = tea.Batch(cmd, m.ahead(rows[i+1].Number))
	}
	return cmd
}

// ahead reads an issue unless what is known of it is recent.
func (m *model) ahead(number int) tea.Cmd {
	if r := m.reads[number]; r != nil && (r.pending > 0 || r.issue != nil && m.Now().Sub(r.at) < time.Minute) {
		return nil
	}
	return m.read(number, nil)
}

func (m *model) read(number int, then *action) tea.Cmd {
	r := m.reads[number]
	if r == nil {
		r = &read{fresh: -1}
		m.reads[number] = r
	}
	m.seq++
	r.pending++
	seq := m.seq
	return func() tea.Msg {
		issue, err := m.Read(m.ctx, number)
		return readMsg{number, seq, issue, err, then}
	}
}

func (m *model) wasRead(msg readMsg) tea.Cmd {
	r := m.reads[msg.number]
	r.pending--
	var changes []string
	switch {
	case msg.err != nil:
		r.trouble = msg.err.Error()
	case msg.seq > r.applied:
		changes = m.take(r, msg)
	}
	if msg.then != nil && msg.then == m.act {
		m.act.warn = append(m.act.warn, changes...)
		return m.answered(msg.err)
	}
	if msg.number != m.chosen || !m.open {
		return nil
	}
	switch {
	case msg.err != nil && r.issue != nil:
		m.note = note{text: "Could not read this issue again: " + r.trouble + ". This is how it was " + ago(m.Now(), r.at) + "."}
	case len(changes) > 0 && m.act != nil:
		m.act.warn = append(m.act.warn, changes...)
	case len(changes) > 0:
		m.note = note{text: strings.Join(changes, " ")}
	}
	return nil
}

// take makes what was read the known state of an issue, and says in what it
// differs from what the person has seen.
func (m *model) take(r *read, msg readMsg) (changes []string) {
	old, now := r.issue, &msg.issue
	r.issue, r.at, r.applied, r.trouble = now, m.Now(), msg.seq, ""
	row := at(m.rows, msg.number)
	switch {
	case old == nil && row >= 0 && m.rows[row].State != now.State,
		old != nil && old.State != now.State:
		changes = append(changes, "It was "+ended(now)+" on GitHub meanwhile.")
	}
	if old != nil {
		if n := now.CommentCount - old.CommentCount; n > 0 {
			r.fresh = max(len(now.Comments)-n, 0)
			changes = append(changes, plural(n, "new comment")+" came in meanwhile.")
			if m.open && msg.number == m.chosen {
				m.top = 0
				m.layOut()
				m.top = m.body.heads[r.fresh+1] + 1
			}
		}
		if old.Title != now.Title || old.Body != now.Body {
			changes = append(changes, "Its title or text was edited meanwhile.")
		}
	}
	if row >= 0 {
		m.rows = slices.Clone(m.rows)
		m.rows[row] = *now
	}
	return changes
}

// jump goes to the heading of the next or previous comment.
func (m *model) jump(by int) {
	i := m.body.section(m.top) + by
	if i >= 0 && i < len(m.body.heads) {
		m.top = m.body.heads[i] + 1
	} else if i < 0 {
		m.top = 0
	}
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// leftover is what the shell still shows after the screen.
func (m *model) leftover() []string {
	lines := m.done
	if m.act != nil && (m.act.step == sending || m.act.step == verifying) {
		lines = append(lines, "Not known whether GitHub "+m.act.did()+". Look before you do it again.")
	}
	for _, i := range slices.Sorted(maps.Keys(m.mine)) {
		if text := m.Drafts.Get(i); strings.TrimSpace(text) == "" {
			continue
		} else if m.saved != nil {
			lines = append(lines, fmt.Sprintf("Your unsent comment on #%d could not be saved (%v). Here it is:\n%s", i, m.saved, output.Visible(text)))
		} else {
			lines = append(lines, fmt.Sprintf("Your unsent comment on #%d is kept in %s. Press c on that issue to go on.", i, m.Drafts.path(i)))
		}
	}
	return lines
}
