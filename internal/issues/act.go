package issues

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
)

type step int

// An action goes through these in order. Each write waits for a person to
// choose it, after GitHub was asked how the issue is now. When a write returns
// an error, GitHub is asked whether it was carried out all the same.
const (
	writing step = iota
	checking
	asking
	sending
	verifying
)

// action is the one thing being done to the open issue.
type action struct {
	// number is the issue it is for, whatever becomes of the list.
	number  int
	comment bool
	step    step
	options []option
	pick    int
	// warn is what a person should know before going on.
	warn []string
	// same is how many comments with this text there were before it was sent.
	same int
}

// option is an answer to the question. The first one does nothing.
type option struct{ label, reason string }

const reopen = "REOPEN"

var (
	posts   = []option{{"Go on writing", ""}, {"Post it", ""}}
	closes  = []option{{"Leave it open", ""}, {"Close as completed", "COMPLETED"}, {"Close as not planned", "NOT_PLANNED"}, {"Close as duplicate", "DUPLICATE"}}
	reopens = []option{{"Leave it closed", ""}, {"Reopen it", reopen}}
)

func (a *action) waiting() bool {
	return a != nil && (a.step == checking || a.step == sending || a.step == verifying)
}

func (a *action) reason() string { return a.options[a.pick].reason }

// did is what the write does, in the past tense.
func (a *action) did() string {
	on := fmt.Sprintf("#%d", a.number)
	switch {
	case a.comment:
		return "posted your comment on " + on
	case a.reason() == reopen:
		return "reopened " + on
	}
	return "closed " + on + " as " + words(a.reason())
}

func words(reason string) string { return strings.ToLower(strings.ReplaceAll(reason, "_", " ")) }

func ended(i *Issue) string {
	if i.State == "OPEN" {
		return "reopened"
	}
	return strings.TrimSuffix("closed as "+words(i.StateReason), " as ")
}

func (m *model) issue() *Issue {
	if r := m.reads[m.chosen]; r != nil {
		return r.issue
	}
	return nil
}

// begin starts a comment (c), or closing or reopening (x).
func (m *model) begin(key string) tea.Cmd {
	i := m.issue()
	if i == nil {
		m.note = note{text: "Nothing can be done before the issue has been read."}
		return nil
	}
	m.note, m.keys = note{}, false
	if key == "c" {
		m.act = &action{number: m.chosen, comment: true, options: posts}
		m.text = editor{before: typable(m.Drafts.Get(m.chosen))}
		return nil
	}
	m.act = &action{number: m.chosen, options: closes}
	if i.State != "OPEN" {
		m.act.options = reopens
	}
	return m.check()
}

func (m *model) check() tea.Cmd {
	m.act.step, m.act.pick, m.act.warn = checking, 0, nil
	return m.read(m.act.number, m.act)
}

func (m *model) pressAct(key string, msg tea.KeyPressMsg) tea.Cmd {
	a := m.act
	if key == "pgup" || key == "pgdown" {
		m.top += steps(key, m.bodyRoom(), len(m.body.lines))
		return nil
	}
	switch a.step {
	case writing:
		switch key {
		case "esc":
			m.act = nil
			if m.Drafts.Get(a.number) != "" {
				m.note = note{good: true, text: "Your comment is kept, not posted. Press c to go on."}
			}
		case "ctrl+s":
			if strings.TrimSpace(m.text.text()) == "" {
				a.warn = []string{"There is nothing to post yet."}
				return nil
			}
			return m.check()
		case "ctrl+o":
			return m.edit()
		default:
			m.typed(m.text.press(key, msg.Text, m.measure()-2))
		}
	case checking:
		if key == "esc" {
			m.back()
		}
	case asking:
		// Only arrows choose: letters may still be meant for the text.
		switch key {
		case "esc":
			m.back()
		case "up":
			a.pick = max(a.pick-1, 0)
		case "down":
			a.pick = min(a.pick+1, len(a.options)-1)
		case "enter":
			if a.pick == 0 {
				m.back()
				return nil
			}
			return m.send()
		}
	}
	return nil
}

// back leaves the question, to the text if there is one. A check that is still
// under way must not bring the question up again, hence the copy.
func (m *model) back() {
	if !m.act.comment {
		m.act = nil
		return
	}
	a := *m.act
	a.step, a.warn = writing, nil
	m.act = &a
}

// answered goes on once GitHub said how the issue is, or did not.
func (m *model) answered(err error) tea.Cmd {
	a, i := m.act, m.issue()
	if a.step == checking {
		switch {
		case err != nil:
			m.failed("GitHub could not be asked how the issue is now, so nothing was sent: " + err.Error())
		case !a.comment && (i.State == "OPEN") == (a.options[1].reason == reopen):
			m.act, m.note = nil, note{text: strings.Join(a.warn, " ") + " Nothing was sent."}
		default:
			a.step = asking
			if a.comment {
				if a.same = m.same(); a.same > 0 {
					a.warn = append(a.warn, "You already posted this same text here.")
				}
			}
		}
		return nil
	}
	lost := a.warn[0]
	switch {
	case err != nil:
		m.done = append(m.done, "Not known whether GitHub "+a.did()+": "+lost)
		m.failed("Not known whether GitHub " + a.did() + ". The call failed (" + lost + "), and so did looking. Look again with r before you repeat it.")
	case a.comment && m.same() > a.same, !a.comment && (i.State == "OPEN") == (a.reason() == reopen):
		m.succeeded(" The answer got lost, but GitHub shows it.")
	default:
		m.failed("The call failed (" + lost + "), and GitHub does not show that it " + a.did() + ".")
	}
	return nil
}

// same counts the comments of this person that say what is being written.
func (m *model) same() (n int) {
	plain := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	for _, c := range m.issue().Comments {
		if c.Mine && plain(c.Body) == plain(m.text.text()) {
			n++
		}
	}
	return n
}

func (m *model) failed(why string) {
	m.back()
	if m.act != nil {
		m.act.warn = []string{why}
		return
	}
	m.note = note{text: why}
}

func (m *model) succeeded(more string) {
	did := m.act.did()
	if m.act.comment {
		m.save("")
	}
	m.done = append(m.done, strings.ToUpper(did[:1])+did[1:]+": "+m.issue().URL)
	m.note = note{good: true, text: "You " + did + "." + more}
	m.act = nil
}

func (m *model) send() tea.Cmd {
	a, n, body := m.act, m.act.number, m.text.text()
	a.step, a.warn = sending, nil
	return func() tea.Msg {
		var err error
		switch {
		case a.comment:
			err = m.Comment(m.ctx, n, body)
		case a.reason() == reopen:
			err = m.Reopen(m.ctx, n)
		default:
			err = m.Close(m.ctx, n, a.reason())
		}
		return wroteMsg{a, err}
	}
}

func (m *model) wrote(msg wroteMsg) tea.Cmd {
	a, r := m.act, m.reads[m.act.number]
	// What was asked before the write does not show it.
	r.applied = m.seq
	if msg.err != nil {
		a.step, a.warn = verifying, []string{msg.err.Error()}
		return m.read(a.number, a)
	}
	i := *r.issue
	switch {
	case a.comment:
		i.Comments = append(i.Comments[:len(i.Comments):len(i.Comments)], Comment{Author: i.Viewer, Mine: true, CreatedAt: m.Now(), Body: m.text.text()})
		i.CommentCount++
		m.top = len(m.body.lines) + 1<<20
	case a.reason() == reopen:
		i.State, i.StateReason = "OPEN", "REOPENED"
	default:
		i.State, i.StateReason = "CLOSED", a.reason()
	}
	i.UpdatedAt = m.Now()
	m.take(r, readMsg{number: a.number, seq: m.seq, issue: i})
	r.fresh = -1
	m.succeeded("")
	// It is not read again now: an answer from before the write would look as if
	// somebody had undone it.
	return nil
}

// typed keeps on disk what a key or a paste did to the text.
func (m *model) typed(changed bool) {
	if changed {
		m.act.warn = nil
		m.save(m.text.text())
	}
}

func (m *model) save(text string) {
	m.mine[m.act.number] = true
	if m.saved = m.Drafts.Set(m.act.number, text); m.saved != nil && m.act != nil {
		m.act.warn = []string{"This text is not saved on disk: " + m.saved.Error()}
	}
}

// edit opens the text in the editor of the person.
func (m *model) edit() tea.Cmd {
	m.save(m.text.text())
	if m.saved != nil {
		return nil
	}
	path := m.Drafts.path(m.act.number)
	if m.text.text() == "" {
		if m.saved = os.MkdirAll(m.Drafts.Dir, 0o700); m.saved != nil {
			return nil
		}
	}
	editor := cmp.Or(os.Getenv("VISUAL"), os.Getenv("EDITOR"), "vi")
	return tea.ExecProcess(exec.CommandContext(m.ctx, "sh", "-c", editor+` "$1"`, "sh", path), func(err error) tea.Msg { return editedMsg{err} })
}

func (m *model) edited(err error) {
	if m.act == nil {
		return
	}
	b, readErr := os.ReadFile(m.Drafts.path(m.act.number))
	if err == nil && (readErr == nil || os.IsNotExist(readErr)) {
		m.text = editor{before: typable(strings.TrimRight(string(b), "\n"))}
		m.save(m.text.text())
		return
	}
	m.act.warn = []string{"The editor did not work: " + cmp.Or(err, readErr).Error()}
}
