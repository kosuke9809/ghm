package commands_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// issueTracker is o/r on GitHub, whose issues are all by me. It has the labels
// bug and question.
type issueTracker struct {
	*fakeREST
	issues []trackedIssue
}

type trackedIssue struct {
	title, body string
	labels      []string
	// unseen is how many more looks miss the issue.
	unseen int
}

// trackIssues makes an issueTracker that answers a new issue with create, or
// normally without it.
func trackIssues(t *testing.T, create func(*issueTracker, trackedIssue) (int, string), issues ...trackedIssue) *issueTracker {
	tr := &issueTracker{issues: issues}
	if create == nil {
		create = func(tr *issueTracker, i trackedIssue) (int, string) {
			tr.issues = append(tr.issues, i)
			return 201, i.rest(len(tr.issues))
		}
	}
	tr.fakeREST = restAPI(t, map[string]route{
		"GET /user": reply(200, `{"login":"me"}`),
		"POST /graphql": func(c restCall) (int, string) {
			if !strings.Contains(c.Body, `"login":"me"`) {
				t.Errorf("looked for the issues of someone else: %s", c.Body)
			}
			var nodes []string
			for n := range tr.issues {
				if i := &tr.issues[n]; i.unseen > 0 {
					i.unseen--
				} else {
					nodes = append(nodes, i.graphQL(n+1))
				}
			}
			slices.Reverse(nodes)
			return 200, data(`{"repository":{"issues":{"nodes":[` + strings.Join(nodes, ",") + `]}}}`)
		},
		"GET /repos/o/r/labels/{name}": func(c restCall) (int, string) {
			if strings.HasSuffix(c.Path, "/bug") || strings.HasSuffix(c.Path, "/question") {
				return 200, `{}`
			}
			return 404, `{"message":"Not Found"}`
		},
		"POST /repos/o/r/issues": func(c restCall) (int, string) {
			var i struct {
				Title, Body string
				Labels      []string
			}
			if err := json.Unmarshal([]byte(c.Body), &i); err != nil {
				t.Error(err)
			}
			return create(tr, trackedIssue{title: i.Title, body: i.Body, labels: i.Labels})
		},
		"POST /repos/o/r/issues/{n}/labels": func(c restCall) (int, string) {
			var add struct{ Labels []string }
			if err := json.Unmarshal([]byte(c.Body), &add); err != nil {
				t.Error(err)
			}
			i := &tr.issues[0]
			i.labels = append(i.labels, add.Labels...)
			return 200, i.labelsJSON()
		},
	})
	return tr
}

func (i trackedIssue) labelsJSON() string {
	names := make([]string, len(i.labels))
	for n, l := range i.labels {
		names[n] = `{"name":` + marshal(l) + `}`
	}
	return `[` + strings.Join(names, ",") + `]`
}

func (i trackedIssue) rest(number int) string {
	return fmt.Sprintf(`{"number":%d,"html_url":"https://github.com/o/r/issues/%[1]d","title":%s,"state":"open","labels":%s}`,
		number, marshal(i.title), i.labelsJSON())
}

func (i trackedIssue) graphQL(number int) string {
	return fmt.Sprintf(`{"number":%d,"url":"https://github.com/o/r/issues/%[1]d","title":%s,"body":%s,"state":"OPEN","labels":{"nodes":%s}}`,
		number, marshal(i.title), marshal(i.body), i.labelsJSON())
}

type createdIssue struct {
	Number   int
	URL      string
	State    string
	Labels   []struct{ Name string }
	Existing bool
	Warnings []struct{ Step, Error string }
}

func TestIssueCreate(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		name        string
		args        []string
		stdin       string
		interactive bool
		want        string
	}{
		{"all flags", []string{"-t", "Crash", "-b", "It crashes", "-l", "bug,question", "-l", "BUG"}, "", false, `{"body":"It crashes","labels":["bug","question"],"title":"Crash"}`},
		{"a body from stdin", []string{"--title", "Crash", "--body-file", "-"}, "Line 1\nLine 2\n", false, `{"body":"Line 1\nLine 2\n","title":"Crash"}`},
		{"only a title", []string{"--title", "Crash"}, "", false, `{"body":"","title":"Crash"}`},
		{"a title typed at the terminal", nil, "Typed\n", true, `{"body":"","title":"Typed"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := trackIssues(t, nil, trackedIssue{title: "Crash", body: "Another one"})

			got := run(t, opts{api: tr.Server, stdin: tt.stdin, interactive: tt.interactive}, append([]string{"issue", "create"}, tt.args...)...)

			if got.code != output.OK || got.stdout != "https://github.com/o/r/issues/2\n" {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if want := []string{"POST /repos/o/r/issues " + tt.want}; !reflect.DeepEqual(tr.Writes(), want) {
				t.Errorf("writes = %q, want %q", tr.Writes(), want)
			}
			assertNoSecret(t, got)
		})
	}
}

func TestIssueCreateReturnsTheIssueThatIsThere(t *testing.T) {
	githubRepo(t)
	tr := trackIssues(t, nil, trackedIssue{title: "Crash", body: "Line 1\r\nLine 2", labels: []string{"bug"}})

	got := run(t, opts{api: tr.Server}, "issue", "create", "--title", "Crash", "--body", "Line 1\nLine 2\n", "--label", "bug,question", "--json")

	i := decode[createdIssue](t, got.stdout)
	if got.code != output.OK || !i.Existing || i.Number != 1 || i.State != "OPEN" || len(i.Labels) != 2 || i.Warnings == nil {
		t.Errorf("got %d %+v", got.code, i)
	}
	if want := []string{`POST /repos/o/r/issues/1/labels {"labels":["question"]}`}; !reflect.DeepEqual(tr.Writes(), want) {
		t.Errorf("writes = %q, want %q", tr.Writes(), want)
	}
}

// Someone runs the command again until it succeeds. However GitHub fails, that
// makes one issue.
func TestIssueCreateMakesOneIssueWhateverGitHubAnswers(t *testing.T) {
	cut := func(*issueTracker, trackedIssue) (int, string) { panic(http.ErrAbortHandler) }
	keep := func(unseen int) func(*issueTracker, trackedIssue) {
		return func(tr *issueTracker, i trackedIssue) {
			i.unseen = unseen
			tr.issues = append(tr.issues, i)
		}
	}
	badGateway := func(*issueTracker, trackedIssue) (int, string) { return 502, `{"message":"Server Error"}` }
	tests := []struct {
		name   string
		kept   func(*issueTracker, trackedIssue)
		answer func(*issueTracker, trackedIssue) (int, string)
		runs   int
	}{
		{"the answer is cut off", keep(0), cut, 1},
		{"a 502 after it is created", keep(0), badGateway, 1},
		{"it shows up only at the last look", keep(3), badGateway, 1},
		{"it shows up only after ghm gave up", keep(4), badGateway, 2},
		{"it is not created", nil, badGateway, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			failed := false
			tr := trackIssues(t, func(tr *issueTracker, i trackedIssue) (int, string) {
				if failed {
					tr.issues = append(tr.issues, i)
					return 201, i.rest(len(tr.issues))
				}
				failed = true
				if tt.kept != nil {
					tt.kept(tr, i)
				}
				return tt.answer(tr, i)
			})

			runs, clock := 0, &fakeClock{}
			for got := (result{code: output.Unexpected}); got.code != output.OK && runs < 5; {
				runs++
				got = run(t, opts{api: tr.Server, clock: clock}, "issue", "create", "--title", "Crash", "--body", "It crashes", "--json", "number")
			}

			if len(tr.issues) != 1 || runs != tt.runs {
				t.Errorf("%d issues after %d runs, want 1 after %d", len(tr.issues), runs, tt.runs)
			}
		})
	}
}

func TestIssueCreateWarnsOfDroppedLabels(t *testing.T) {
	githubRepo(t)
	tr := trackIssues(t, func(_ *issueTracker, i trackedIssue) (int, string) {
		i.labels = nil
		return 201, i.rest(1)
	})

	got := run(t, opts{api: tr.Server}, "issue", "create", "--title", "Crash", "--label", "bug", "--json")

	if i := decode[createdIssue](t, got.stdout); got.code != output.OK || len(i.Warnings) != 1 || i.Warnings[0].Step != "label" || i.Existing {
		t.Errorf("got %d %+v", got.code, i)
	}
	if !strings.Contains(got.stderr, "warning: could not add label") {
		t.Errorf("stderr = %q", got.stderr)
	}
}

func TestIssueCreateRefusals(t *testing.T) {
	githubRepo(t)
	refuse := func(*issueTracker, trackedIssue) (int, string) {
		return 410, `{"message":"Issues are disabled for this repo"}`
	}
	tests := []struct {
		name   string
		args   []string
		code   output.ExitCode
		kind   string
		writes int
	}{
		{"no title", []string{"--body", "x"}, output.Usage, "usage", 0},
		{"an empty title", []string{"--title", " "}, output.Usage, "usage", 0},
		{"an unknown label", []string{"--title", "x", "--label", "tpyo"}, output.NotFound, "label_not_found", 0},
		{"GitHub refuses", []string{"--title", "x"}, output.Unexpected, "unexpected", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := trackIssues(t, refuse)

			got := run(t, opts{api: tr.Server}, append([]string{"issue", "create", "--json"}, tt.args...)...)

			if e := jsonError(t, got.stderr); got.code != tt.code || e["kind"] != tt.kind || len(tr.Writes()) != tt.writes {
				t.Errorf("got %d %v and writes %q", got.code, e, tr.Writes())
			}
		})
	}
}

func TestIssueCreateDryRunWritesNothing(t *testing.T) {
	githubRepo(t)
	tr := trackIssues(t, nil)

	got := run(t, opts{api: tr.Server}, "issue", "create", "--title", "Crash", "--label", "bug", "--dry-run", "--json")

	if want := `"path":"/repos/o/r/issues"`; got.code != output.OK || !strings.Contains(strings.ReplaceAll(got.stdout, `": "`, `":"`), want) {
		t.Errorf("got %d %q, want %s", got.code, got.stdout, want)
	}
	if w := tr.Writes(); w != nil || len(auditLog(t)) != 0 {
		t.Errorf("wrote %q", w)
	}
}
