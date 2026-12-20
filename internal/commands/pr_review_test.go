package commands_test

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const submittedURL = "https://github.com/o/r/pull/7#pullrequestreview-5"

// submitAPI has pull request 7, whose head is commit abc123, and accepts
// every review of it. own makes it the viewer's own.
func submitAPI(t *testing.T, own bool) *fakeREST {
	return restAPI(t, map[string]route{
		"POST /graphql": reply(200, data(fmt.Sprintf(`{"repository":{"pullRequest":{"headRefOid":"abc123","viewerDidAuthor":%t}}}`, own))),
		"POST /repos/{owner}/{repo}/pulls/{n}/reviews": func(c restCall) (int, string) {
			state := map[string]string{"APPROVE": "APPROVED", "REQUEST_CHANGES": "CHANGES_REQUESTED", "COMMENT": "COMMENTED"}[decodeEvent(c.Body)]
			return 200, `{"id":5,"node_id":"PRR_5","html_url":"` + submittedURL + `","state":"` + state +
				`","body":"Text","commit_id":"abc123","user":{"login":"me"},"submitted_at":"2026-01-01T00:00:00Z"}`
		},
	})
}

func decodeEvent(body string) string {
	_, after, _ := strings.Cut(body, `"event":"`)
	event, _, _ := strings.Cut(after, `"`)
	return event
}

func TestPRReviewNamesTheHeadCommit(t *testing.T) {
	githubRepo(t)
	file := filepath.Join(t.TempDir(), "review.md")
	writeFile(t, file, "From a file\n")
	tests := []struct {
		name string
		args []string
		sent string
	}{
		{"approve", []string{"--approve"}, `{"commit_id":"abc123","event":"APPROVE"}`},
		{"approve with a body", []string{"-a", "-b", "Good"}, `{"body":"Good","commit_id":"abc123","event":"APPROVE"}`},
		{"request changes", []string{"--request-changes", "--body", "No"}, `{"body":"No","commit_id":"abc123","event":"REQUEST_CHANGES"}`},
		{"request changes from a file", []string{"-r", "-F", file}, `{"body":"From a file\n","commit_id":"abc123","event":"REQUEST_CHANGES"}`},
		{"comment from stdin", []string{"-c", "--body-file", "-"}, `{"body":"Typed\n","commit_id":"abc123","event":"COMMENT"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := submitAPI(t, false)

			got := run(t, opts{api: api.Server, stdin: "Typed\n"}, append([]string{"pr", "review", "7"}, tt.args...)...)

			if got.code != output.OK || got.stdout != submittedURL+"\n" || !strings.Contains(got.stderr, "abc123") {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if want := []string{"POST /repos/o/r/pulls/7/reviews " + tt.sent}; !reflect.DeepEqual(api.Writes(), want) {
				t.Errorf("sent %q, want %q", api.Writes(), want)
			}
			assertNoSecret(t, got)
		})
	}
}

func TestPRReviewJSONAndAuditLog(t *testing.T) {
	githubRepo(t)

	got := run(t, opts{api: submitAPI(t, false).Server}, "pr", "review", "https://github.com/o/r/pull/7", "--approve", "--json")

	want := map[string]any{"id": "PRR_5", "url": submittedURL, "author": map[string]any{"login": "me"}, "state": "APPROVED", "body": "Text",
		"submittedAt": "2026-01-01T00:00:00Z", "commit": map[string]any{"oid": "abc123"}}
	if r := decode[map[string]any](t, got.stdout); got.code != output.OK || got.stderr != "" || !reflect.DeepEqual(r, want) {
		t.Errorf("got %d %v %q, want %v", got.code, r, got.stderr, want)
	}
	assertLogged(t, "o/r", map[string]any{"status": 200.0, "url": submittedURL}, nil)
}

func TestPRReviewRejectsAnIncompleteCommandLineBeforeAnyRequest(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		name        string
		args        []string
		interactive bool
		says        string
	}{
		{"no kind", nil, false, "--approve, --request-changes or --comment"},
		{"a body without a kind", []string{"--body", "x"}, false, "--approve, --request-changes or --comment"},
		{"a body without a kind at a terminal", []string{"--body", "x"}, true, "--approve, --request-changes or --comment"},
		{"two kinds", []string{"--approve", "--comment", "--body", "x"}, false, "approve comment"},
		{"request changes without a body", []string{"--request-changes"}, false, "--body"},
		{"comment without a body", []string{"--comment"}, false, "--body"},
		{"a blank body", []string{"--comment", "--body", " \n"}, false, "empty"},
		{"two bodies", []string{"--comment", "--body", "x", "--body-file", "-"}, false, "body-file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := submitAPI(t, false)

			got := run(t, opts{api: api.Server, interactive: tt.interactive}, append([]string{"pr", "review", "7"}, tt.args...)...)

			if got.code != output.Usage || !strings.Contains(got.stderr, tt.says) {
				t.Errorf("got %d %q", got.code, got.stderr)
			}
			if calls := api.Calls(); len(calls) != 0 {
				t.Errorf("sent %v, want nothing", calls)
			}
		})
	}
}

func TestPRReviewAsksAtATerminal(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		name, stdin string
		args        []string
		code        output.ExitCode
		sent        []string
	}{
		{"approve", "1\n\n", nil, output.OK, []string{`{"commit_id":"abc123","event":"APPROVE"}`}},
		{"approve with a body", "1\nGood\n", nil, output.OK, []string{`{"body":"Good","commit_id":"abc123","event":"APPROVE"}`}},
		{"request changes", "2\nNo\n", nil, output.OK, []string{`{"body":"No","commit_id":"abc123","event":"REQUEST_CHANGES"}`}},
		{"comment without text", "3\n\n", nil, output.Usage, nil},
		{"an invalid choice", "4\n", nil, output.Usage, nil},
		{"nothing typed", "", nil, output.Usage, nil},
		{"only the body is missing", "Typed\n", []string{"--comment"}, output.OK, []string{`{"body":"Typed","commit_id":"abc123","event":"COMMENT"}`}},
		{"nothing is missing", "Typed\n", []string{"--approve"}, output.OK, []string{`{"commit_id":"abc123","event":"APPROVE"}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := submitAPI(t, false)

			got := run(t, opts{api: api.Server, interactive: true, stdin: tt.stdin}, append([]string{"pr", "review", "7"}, tt.args...)...)

			var want []string
			for _, body := range tt.sent {
				want = append(want, "POST /repos/o/r/pulls/7/reviews "+body)
			}
			if got.code != tt.code || !reflect.DeepEqual(api.Writes(), want) {
				t.Errorf("got %d %q, sent %q, want %d %q", got.code, got.stderr, api.Writes(), tt.code, want)
			}
		})
	}
}

// The head is read before the questions, so that the review does not cover a
// push made while someone types.
func TestPRReviewReadsThePullRequestBeforeItAsks(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, map[string]route{"POST /graphql": reply(200, gqlError("NOT_FOUND"))})

	got := run(t, opts{api: api.Server, interactive: true, stdin: "1\n\n"}, "pr", "review", "7")

	if got.code != output.NotFound || strings.Contains(got.stderr, "What kind") {
		t.Errorf("got %d %q, want 5 and no question", got.code, got.stderr)
	}
}

func TestPRReviewOfOnesOwnPullRequestCanOnlyComment(t *testing.T) {
	githubRepo(t)
	for _, args := range [][]string{{"--approve"}, {"--request-changes", "--body", "x"}, {"--approve", "--dry-run"}} {
		api := submitAPI(t, true)

		got := run(t, opts{api: api.Server}, append([]string{"pr", "review", "7", "--json"}, args...)...)

		if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "own_pull_request" || !strings.Contains(e["hint"].(string), "--comment") {
			t.Errorf("%v: got %d %v", args, got.code, e)
		}
		if writes, log := api.Writes(), auditLog(t); len(writes)+len(log) != 0 {
			t.Errorf("%v: sent %v and logged %v, want nothing", args, writes, log)
		}
	}

	got := run(t, opts{api: submitAPI(t, true).Server}, "pr", "review", "7", "--comment", "--body", "x")

	if got.code != output.OK || got.stdout != submittedURL+"\n" {
		t.Errorf("--comment: got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestPRReviewDryRunSendsAndLogsNothing(t *testing.T) {
	githubRepo(t)
	api := submitAPI(t, false)

	got := run(t, opts{api: api.Server}, "pr", "review", "7", "--approve", "--dry-run", "--json")

	want := `{"operations":[{"method":"POST","path":"/repos/o/r/pulls/7/reviews","body":{"commit_id":"abc123","event":"APPROVE"}}]}` + "\n"
	if got.code != output.OK || got.stdout != want {
		t.Errorf("got %d %q, want %q", got.code, got.stdout, want)
	}
	if writes, log := api.Writes(), auditLog(t); len(writes)+len(log) != 0 {
		t.Errorf("sent %v and logged %v, want nothing", writes, log)
	}
}

func TestPRReviewRefusalIsClassifiedAndLogged(t *testing.T) {
	tests := []struct {
		status int
		body   string
		code   output.ExitCode
		kind   string
		says   string
	}{
		{422, `{"message":"Unprocessable Entity","errors":["The commitOID is not part of the pull request"]}`, output.Usage, "validation_failed", "commitOID"},
		{403, `{"message":"Must have write access"}`, output.Forbidden, "missing_scope", "write access"},
		{404, `{"message":"Not Found"}`, output.NotFound, "not_found", "404"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			githubRepo(t)
			api := restAPI(t, map[string]route{
				"POST /graphql": reply(200, data(`{"repository":{"pullRequest":{"headRefOid":"abc123"}}}`)),
				"POST /repos/{owner}/{repo}/pulls/{n}/reviews": reply(tt.status, tt.body),
			})

			got := run(t, opts{api: api.Server}, "pr", "review", "7", "--approve", "--json")

			e := jsonError(t, got.stderr)
			if message, _ := e["message"].(string); got.code != tt.code || e["kind"] != tt.kind || !strings.Contains(message, tt.says) || got.stdout != "" {
				t.Errorf("got %d %v %q", got.code, e, got.stdout)
			}
			assertLogged(t, "o/r", map[string]any{"status": float64(tt.status)}, tt.kind)
		})
	}
}
