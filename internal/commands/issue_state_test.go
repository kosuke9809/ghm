package commands_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// statefulIssue serves issue 7 of o/r in state, for reason. Comments answer
// with commentStatus.
func statefulIssue(t *testing.T, state, reason string, commentStatus int) *fakeREST {
	return restAPI(t, map[string]route{
		"POST /graphql": func(restCall) (int, string) {
			return 200, data(fmt.Sprintf(`{"repository":{"issue":{"number":7,"title":"Crash","url":"https://github.com/o/r/issues/7","state":%q,"stateReason":%q}}}`,
				strings.ToUpper(state), strings.ToUpper(reason)))
		},
		"PATCH /repos/o/r/issues/7": func(c restCall) (int, string) {
			change := struct {
				State  string
				Reason string `json:"state_reason"`
			}{}
			if err := json.Unmarshal([]byte(c.Body), &change); err != nil {
				t.Error(err)
			}
			state, reason = change.State, change.Reason
			return 200, fmt.Sprintf(`{"number":7,"title":"Crash","html_url":"https://github.com/o/r/issues/7","state":%q,"state_reason":%q}`, state, reason)
		},
		"POST /repos/o/r/issues/7/comments": func(restCall) (int, string) { return commentStatus, `{"message":"answer"}` },
	})
}

func TestIssueCloseAndReopen(t *testing.T) {
	githubRepo(t)
	const patch, comment = `PATCH /repos/o/r/issues/7 `, `POST /repos/o/r/issues/7/comments `
	tests := []struct {
		name          string
		state, reason string
		args          []string
		want          []string
		wantState     string
		wantReason    string
	}{
		{"close", "open", "", []string{"close", "7"}, []string{patch + `{"state":"closed"}`}, "CLOSED", ""},
		{"close for a reason, then comment", "open", "", []string{"close", "7", "-r", "not planned", "-c", "See #1"},
			[]string{patch + `{"state":"closed","state_reason":"not_planned"}`, comment + `{"body":"See #1"}`}, "CLOSED", "NOT_PLANNED"},
		{"a closed one keeps the comment", "closed", "completed", []string{"close", "7", "--comment", "Fixed"}, []string{comment + `{"body":"Fixed"}`}, "CLOSED", "COMPLETED"},
		{"a closed one for the same reason", "closed", "completed", []string{"close", "7", "--reason", "completed"}, nil, "CLOSED", "COMPLETED"},
		{"a closed one for another reason", "closed", "completed", []string{"close", "7", "--reason", "duplicate"},
			[]string{patch + `{"state":"closed","state_reason":"duplicate"}`}, "CLOSED", "DUPLICATE"},
		{"reopen", "closed", "completed", []string{"reopen", "https://github.com/o/r/issues/7", "-c", "Back"},
			[]string{patch + `{"state":"open"}`, comment + `{"body":"Back"}`}, "OPEN", ""},
		{"reopen an open one", "open", "", []string{"reopen", "7"}, nil, "OPEN", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := statefulIssue(t, tt.state, tt.reason, 201)

			got := run(t, opts{api: api.Server}, append(append([]string{"issue"}, tt.args...), "--json")...)

			i := decode[struct{ State, StateReason string }](t, got.stdout)
			if got.code != output.OK || i.State != tt.wantState || i.StateReason != tt.wantReason {
				t.Errorf("got %d %+v %q", got.code, i, got.stderr)
			}
			if !reflect.DeepEqual(api.Writes(), tt.want) {
				t.Errorf("writes = %q, want %q", api.Writes(), tt.want)
			}
		})
	}
}

// The issue is closed when the comment fails, so the second run only comments.
func TestIssueCloseRetriesOnlyTheComment(t *testing.T) {
	githubRepo(t)
	api := statefulIssue(t, "open", "", 502)

	first := run(t, opts{api: api.Server}, "issue", "close", "7", "--comment", "Fixed")
	second := run(t, opts{api: api.Server}, "issue", "close", "7", "--comment", "Fixed")

	want := []string{`PATCH /repos/o/r/issues/7 {"state":"closed"}`, `POST /repos/o/r/issues/7/comments {"body":"Fixed"}`, `POST /repos/o/r/issues/7/comments {"body":"Fixed"}`}
	if first.code == output.OK || second.code == output.OK || !reflect.DeepEqual(api.Writes(), want) {
		t.Errorf("got %d, %d and writes %q, want %q", first.code, second.code, api.Writes(), want)
	}
	if !strings.Contains(first.stderr, "issue #7 is closed, but the comment failed") {
		t.Errorf("stderr = %q", first.stderr)
	}
}

func TestIssueCloseRefusals(t *testing.T) {
	githubRepo(t)
	for name, args := range map[string][]string{
		"an unknown reason": {"close", "7", "--reason", "done"},
		"an empty comment":  {"close", "7", "--comment", ""},
		"not an issue":      {"reopen", "main"},
	} {
		t.Run(name, func(t *testing.T) {
			api := statefulIssue(t, "open", "", 201)

			got := run(t, opts{api: api.Server}, append([]string{"issue"}, args...)...)

			if got.code != output.Usage || api.Writes() != nil {
				t.Errorf("got %d %q and writes %q", got.code, got.stderr, api.Writes())
			}
		})
	}
}

func TestIssueCloseDryRunWritesNothing(t *testing.T) {
	githubRepo(t)
	api := statefulIssue(t, "open", "", 201)

	got := run(t, opts{api: api.Server}, "issue", "close", "7", "--comment", "Fixed", "--dry-run")

	if got.code != output.OK || strings.Count(got.stdout, "/repos/o/r/issues/7") != 2 || api.Writes() != nil {
		t.Errorf("got %d %q and writes %q", got.code, got.stdout, api.Writes())
	}
}
