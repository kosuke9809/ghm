package issues

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// stub is a GitHub that a test changes while the screen is open.
type stub struct {
	issue             Issue
	readErr, writeErr error
	writes            []string
}

func (s *stub) List(context.Context) ([]Issue, error) { return []Issue{s.issue}, nil }
func (s *stub) Read(context.Context, int) (Issue, error) {
	i := s.issue
	i.Viewer, i.CommentCount = "you", max(i.CommentCount, len(i.Comments))
	return i, s.readErr
}

func (s *stub) Comment(_ context.Context, _ int, body string) error {
	s.writes = append(s.writes, body)
	return s.writeErr
}

func (s *stub) Close(_ context.Context, _ int, reason string) error {
	s.writes = append(s.writes, reason)
	return s.writeErr
}
func (s *stub) Reopen(context.Context, int) error { return s.writeErr }

func start(t *testing.T, gh GitHub, list []Issue, width, height int) *model {
	m := newModel(t.Context(), Screen{GitHub: gh, Now: time.Now, Title: "Issues", Drafts: OpenDrafts(t.TempDir())}, list)
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

// do runs what a message sets off until nothing is left of it.
func do(m *model, msg tea.Msg) {
	switch msg := msg.(type) {
	case nil, beatMsg:
	case tea.BatchMsg:
		for _, cmd := range msg {
			if cmd != nil {
				do(m, cmd())
			}
		}
	default:
		if _, cmd := m.Update(msg); cmd != nil {
			do(m, cmd())
		}
	}
}

func keys(m *model, presses ...string) {
	named := map[string]tea.Key{
		"enter": {Code: tea.KeyEnter}, "down": {Code: tea.KeyDown}, "esc": {Code: tea.KeyEscape},
		"ctrl+s": {Code: 's', Mod: tea.ModCtrl}, "tab": {Code: tea.KeyTab},
	}
	for _, p := range presses {
		k, ok := named[p]
		if !ok {
			k = tea.Key{Code: rune(p[0]), Text: p}
		}
		do(m, tea.KeyPressMsg(k))
	}
}

func shows(t *testing.T, m *model, want string) {
	t.Helper()
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, want) {
		t.Errorf("no %q in:\n%s", want, screen)
	}
}

func opened(t *testing.T) (*stub, *model) {
	gh := &stub{issue: Issue{Number: 7, Title: "t", State: "OPEN", Body: "b"}}
	m := start(t, gh, []Issue{gh.issue}, 80, 30)
	keys(m, "enter")
	return gh, m
}

func TestAChangeWhileWritingShowsBeforePosting(t *testing.T) {
	gh, m := opened(t)
	keys(m, "c", "h", "i")
	gh.issue.State, gh.issue.StateReason = "CLOSED", "COMPLETED"
	gh.issue.Comments = []Comment{{Author: "x", Body: "Fixed."}}
	keys(m, "ctrl+s")
	shows(t, m, "! It was closed as completed on GitHub meanwhile.")
	shows(t, m, "! 1 new comment came in meanwhile.")
	shows(t, m, "New: Comment 1 of 1 by x")
	shows(t, m, "> Go on writing")
	keys(m, "enter")
	if len(gh.writes) != 0 || m.text.text() != "hi" {
		t.Errorf("writes %q, text %q", gh.writes, m.text.text())
	}
}

func TestNothingIsClosedTwice(t *testing.T) {
	gh, m := opened(t)
	gh.issue.State = "CLOSED"
	keys(m, "x")
	shows(t, m, "Nothing was sent.")
	if m.act != nil {
		t.Error("still asks")
	}
}

func TestACommentOfUnknownFate(t *testing.T) {
	gh, m := opened(t)
	keys(m, "c", "h", "i", "ctrl+s", "down")
	gh.writeErr, gh.readErr = errors.New("cut off"), errors.New("no network")
	keys(m, "enter")
	shows(t, m, "! Not known whether GitHub posted your comment on #7.")
	keys(m, "ctrl+s")
	shows(t, m, "nothing was sent")
	gh.readErr = nil
	gh.issue.Comments = []Comment{{Author: "you", Mine: true, Body: "hi\r\n"}}
	keys(m, "ctrl+s")
	shows(t, m, "! You already posted this same text here.")
	if len(gh.writes) != 1 {
		t.Errorf("writes %q", gh.writes)
	}
}

// gone is a GitHub whose list no longer has the issue that is open.
type gone struct{ stub }

func (g *gone) List(context.Context) ([]Issue, error) {
	return []Issue{{Number: 8, State: "OPEN"}}, nil
}

func TestTheOpenIssueStaysWhenItLeavesTheList(t *testing.T) {
	gh := &gone{stub{issue: Issue{Number: 7, State: "OPEN"}}}
	m := start(t, gh, []Issue{{Number: 7, State: "OPEN"}, {Number: 8, State: "OPEN"}}, 80, 24)
	reload := m.press(tea.KeyPressMsg{Code: 'r', Text: "r"})
	keys(m, "enter", "c", "h", "i")
	do(m, reload())
	shows(t, m, "Your comment on #7")
	keys(m, "ctrl+s")
	shows(t, m, "Post this on #7")
}

func TestWritesThatGoWell(t *testing.T) {
	gh := &stub{issue: Issue{Number: 7, State: "OPEN"}}
	m := start(t, gh, []Issue{gh.issue}, 80, 24)
	keys(m, "enter", "c", "h", "i", "ctrl+s", "down", "enter")
	shows(t, m, "You posted your comment on #7.")
	keys(m, "x", "down", "enter")
	shows(t, m, "You closed #7 as completed.")
	if got := strings.Join(gh.writes, " "); got != "hi COMPLETED" {
		t.Errorf("writes %q", got)
	}
	if text := m.Drafts.Get(7); text != "" {
		t.Errorf("draft %q", text)
	}
}

func TestLettersDoNotAnswerTheQuestion(t *testing.T) {
	gh := &stub{issue: Issue{Number: 7, State: "OPEN"}}
	m := start(t, gh, []Issue{gh.issue}, 80, 24)
	keys(m, "enter", "c", "h", "i", "ctrl+s", "j", "enter", "esc", "x", "j", "enter")
	if len(gh.writes) != 0 {
		t.Errorf("writes %q", gh.writes)
	}
}

func TestDeletingAWordAfterAWideSpace(t *testing.T) {
	e := editor{before: "日本　語"}
	e.press("ctrl+w", "", 40)
	if e.text() != "日本　" {
		t.Errorf("%q", e.text())
	}
}

func TestEveryFrameFits(t *testing.T) {
	gh := &shelf{}
	for n := range 14 {
		i := Issue{Number: 1000 + n, State: "OPEN", Author: "someone", Viewer: "you", Labels: []string{"バグ", "bug"},
			Title: "Evil \x1b[31mred\x1b[0m \x1b]0;owned\x07 \u202egnp.exe 長い題名" + strings.Repeat("です", n),
			Body:  "# Head\r\n\x1b[2J\x1b[H gone\x08\n<!-- hidden\n-->\n```\n\tcode\n```\n" + strings.Repeat("日本語 and words ", 9*n), CommentCount: 3 * n}
		for c := range min(3*n, 30) {
			i.Comments = append(i.Comments, Comment{Author: "a\x1b[1mb", Body: strings.Repeat("- [ ] 仕事\n", c)})
		}
		*gh = append(*gh, i)
	}
	list, _ := gh.List(t.Context())
	for _, size := range [][2]int{{100, 30}, {40, 15}, {20, 8}, {5, 3}, {1, 1}} {
		m := start(t, gh, list, size[0], size[1])
		check := func() {
			lines := strings.Split(m.View().Content, "\n")
			if len(lines) > size[1] {
				t.Fatalf("%v: %d lines", size, len(lines))
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > max(size[0]-1, 0) || strings.ContainsAny(ansi.Strip(line), "\x1b\x07\r\u202e") {
					t.Fatalf("%v: %q", size, line)
				}
			}
		}
		check()
		keys(m, "enter")
		for range 12 {
			for range 6 {
				check()
				keys(m, "tab")
			}
			keys(m, "G", "x")
			check()
			keys(m, "esc", "c")
			do(m, tea.PasteMsg{Content: "日本語\u202e\x1b[31m\nと\tcode"})
			check()
			keys(m, "ctrl+s")
			check()
			keys(m, "esc", "esc", "n")
		}
	}
}

// shelf is a GitHub that only has issues to read.
type shelf []Issue

func (s *shelf) List(context.Context) ([]Issue, error) { return *s, nil }

func (s *shelf) Read(_ context.Context, number int) (Issue, error) {
	return (*s)[at(*s, number)], nil
}
func (s *shelf) Comment(context.Context, int, string) error { return nil }
func (s *shelf) Close(context.Context, int, string) error   { return nil }
func (s *shelf) Reopen(context.Context, int) error          { return nil }

func TestOnlyTheLastCommentsAreHere(t *testing.T) {
	gh := &stub{issue: Issue{Number: 7, State: "OPEN", URL: "https://github.com/o/r/issues/7", CommentCount: 102, Comments: []Comment{{Author: "a"}, {Author: "b"}}}}
	m := start(t, gh, []Issue{gh.issue}, 80, 24)
	keys(m, "enter")
	shows(t, m, "100 earlier comments on https://github.com/o/r/issues/7")
	shows(t, m, "Comment 101 of 102 by a")
	gh.issue.Comments = []Comment{{Author: "b"}, {Author: "c"}}
	gh.issue.CommentCount++
	keys(m, "c", "h", "i", "ctrl+s")
	shows(t, m, "1 new comment came in meanwhile.")
	shows(t, m, "New: Comment 103 of 103 by c")
}
