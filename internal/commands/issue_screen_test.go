package commands_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/output"
)

// issueSite is a GitHub with the open issue #7, which can be commented on and
// closed.
type issueSite struct {
	mu       sync.Mutex
	text     string
	comments []string
	state    string
	writes   []string
	// lose makes the answers to writes get lost.
	lose bool
}

func (s *issueSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if !strings.HasSuffix(r.URL.Path, "/graphql") {
		s.writes = append(s.writes, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		var sent struct{ Body, State string }
		_ = json.Unmarshal(body, &sent)
		if sent.Body != "" {
			s.comments = append(s.comments, sent.Body)
		}
		if sent.State != "" {
			s.state = strings.ToUpper(sent.State)
		}
		if s.lose {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `{"html_url":"https://github.com/o/r/issues/7#made"}`)
		return
	}
	nodes := []map[string]any{}
	for _, c := range s.comments {
		nodes = append(nodes, map[string]any{"author": map[string]any{"login": "me"}, "body": c, "createdAt": "2026-01-02T00:00:00Z", "viewerDidAuthor": true})
	}
	issue := map[string]any{"number": 7, "title": s.text + "It fails", "state": s.state, "url": "https://github.com/o/r/issues/7", "body": s.text + "The body",
		"createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-01T00:00:00Z", "author": map[string]any{"login": "someone"},
		"comments": map[string]any{"totalCount": len(nodes), "nodes": nodes}}
	repository := map[string]any{"issues": map[string]any{"nodes": []any{issue}}, "issue": issue}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"viewer": map[string]any{"login": "me"}, "repository": repository}})
}

// script presses each key once the terminal has shown the text before it. That
// must not be text that was typed: the screen may draw it a letter at a time.
func script(steps ...string) func(string, io.Writer) {
	from := 0
	return func(seen string, keys io.Writer) {
		for len(steps) > 1 {
			at := strings.Index(seen[from:], steps[0])
			if at < 0 {
				return
			}
			from += at + len(steps[0])
			_, _ = io.WriteString(keys, steps[1])
			steps = steps[2:]
		}
	}
}

func TestIssueListInteractive(t *testing.T) {
	const down, ctrlS = "\x1b[B", "\x13"
	for _, lose := range []bool{false, true} {
		t.Run(fmt.Sprint("lose=", lose), func(t *testing.T) {
			gitRepo(t, authtest.Helper(secret), []string{"remote", "add", "origin", "https://github.com/o/r.git"})
			site := &issueSite{state: "OPEN", lose: lose}
			server := httptest.NewServer(site)
			defer server.Close()
			cmd := ghmProcess(t, server.URL, "xterm-256color", "issue", "list", "-i", "-R", "o/r")
			seen := inTerminal(t, cmd, script(
				"Open issues in o/r", "\r",
				"The body", "c",
				"Your comment on", "hi"+ctrlS,
				"Go on writing", down,
				"> ", "\r",
				"posted your comment on", "x",
				"Leave it open", down,
				"> ", "\r",
				"closed", "q",
			))
			if code := cmd.ProcessState.ExitCode(); code != 0 {
				t.Errorf("exit %d", code)
			}
			_, left, _ := strings.Cut(seen, "\x1b[?1049l")
			for _, want := range []string{"Posted your comment on #7: https://github.com/o/r/issues/7", "Closed #7 as completed: https://github.com/o/r/issues/7"} {
				if !strings.Contains(left, want) {
					t.Errorf("no %q in what is left: %q", want, left)
				}
			}
			want := `POST /repos/o/r/issues/7/comments {"body":"hi"}` + "\n" + `PATCH /repos/o/r/issues/7 {"state":"closed","state_reason":"completed"}`
			if got := strings.Join(site.writes, "\n"); got != want {
				t.Errorf("writes:\n%s\nwant:\n%s", got, want)
			}
			log := auditLog(t)
			if len(log) != 2 || log[0]["target"] != "#7 comment" || log[1]["target"] != "#7 close" || (log[0]["error"] == "unexpected") != lose {
				t.Errorf("log %v", log)
			}
		})
	}
}

func TestIssueListInteractiveNeedsAPerson(t *testing.T) {
	gitRepo(t, authtest.Helper(secret), []string{"remote", "add", "origin", "https://github.com/o/r.git"})
	for _, args := range [][]string{{}, {"--json", "number"}, {"--dry-run"}} {
		got := run(t, opts{}, append([]string{"issue", "list", "-i", "-R", "o/r"}, args...)...)
		if got.code != output.Usage || !strings.Contains(got.stderr, "--interactive") {
			t.Errorf("%v: exit %d, %s", args, got.code, got.stderr)
		}
	}
	server := httptest.NewServer(&issueSite{state: "OPEN"})
	defer server.Close()
	if seen := atTerminal(t, server.URL, "dumb", "issue", "list", "-i", "-R", "o/r"); !strings.Contains(seen, "needs a terminal") || strings.Contains(seen, "\x1b") {
		t.Errorf("a dumb terminal saw %q", seen)
	}
}

func TestNothingThatOthersWroteControlsTheIssueScreen(t *testing.T) {
	gitRepo(t, authtest.Helper(secret), []string{"remote", "add", "origin", "https://github.com/o/r.git"})
	server := httptest.NewServer(&issueSite{state: "OPEN", text: hostile, comments: []string{hostile}})
	defer server.Close()
	cmd := ghmProcess(t, server.URL, "xterm-256color", "issue", "list", "-i", "-R", "o/r")
	seen := inTerminal(t, cmd, script("Open issues", "\r", "Opened by", "G", "Comment 1 of 1", "q"))
	for _, bad := range []string{"\x1b]52", "\x1b]0;", "\x1b[8m", "\u202e", "\u2066", "\u009b"} {
		if strings.Contains(seen, bad) {
			t.Errorf("%q reached the terminal", bad)
		}
	}
	if !strings.Contains(seen, "owned") {
		t.Errorf("the hostile text did not get there: %q", seen)
	}
}
