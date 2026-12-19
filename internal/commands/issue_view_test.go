package commands_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const issueViewNode = `{"number":5,"title":"It crashes","state":"CLOSED","stateReason":"COMPLETED","url":"https://github.com/o/r/issues/5",` +
	`"body":"Steps\n1. run it","author":{"login":"alice","id":"U_1","name":"Alice"},` +
	`"labels":{"nodes":[{"id":"L1","name":"bug","description":"","color":"d73a4a"}]},"assignees":{"nodes":[]},"milestone":null,` +
	`"comments":{"nodes":[{"id":"IC_1","author":{"login":"bob"},"authorAssociation":"MEMBER","body":"Fixed in #6","createdAt":"2026-01-01T00:00:00Z",` +
	`"includesCreatedEdit":true,"isMinimized":false,"minimizedReason":null,"reactionGroups":[],"url":"https://github.com/o/r/issues/5#issuecomment-1",` +
	`"viewerDidAuthor":false}]}}`

func issueAPI(t *testing.T, response string) *fakeGraphQL {
	return graphQL(t, func(gqlCall) string { return response })
}

func TestIssueViewFindsTheIssue(t *testing.T) {
	tests := map[string]struct {
		arg  string
		want map[string]any
	}{
		"number":                   {"5", map[string]any{"owner": "o", "repo": "r", "number": 5.0}},
		"URL names the repository": {"https://github.com/up/x/issues/5", map[string]any{"owner": "up", "repo": "x", "number": 5.0}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			api := issueAPI(t, data(`{"repository":{"issue":`+issueViewNode+`}}`))

			got := run(t, opts{api: api.Server}, "issue", "view", tt.arg, "--json", "number")

			calls := api.Calls()
			if got.code != output.OK || got.stdout != `{"number":5}`+"\n" || len(calls) != 1 {
				t.Fatalf("got %d %q %q, %d calls", got.code, got.stdout, got.stderr, len(calls))
			}
			if !strings.Contains(calls[0].Query, "issue(number:$number)") || !reflect.DeepEqual(calls[0].Variables, tt.want) {
				t.Errorf("call = %v", calls[0])
			}
		})
	}
}

func TestIssueViewJSONIsOneObjectWithGHShapes(t *testing.T) {
	githubRepo(t)
	api := issueAPI(t, data(`{"repository":{"issue":`+issueViewNode+`}}`))

	got := run(t, opts{api: api.Server}, "issue", "view", "5", "--json", "title,stateReason,labels,comments")

	want := map[string]any{
		"title":       "It crashes",
		"stateReason": "COMPLETED",
		"labels":      []any{map[string]any{"id": "L1", "name": "bug", "description": "", "color": "d73a4a"}},
		"comments": []any{map[string]any{
			"id": "IC_1", "author": map[string]any{"login": "bob"}, "authorAssociation": "MEMBER", "body": "Fixed in #6",
			"createdAt": "2026-01-01T00:00:00Z", "includesCreatedEdit": true, "isMinimized": false, "minimizedReason": "",
			"reactionGroups": []any{}, "url": "https://github.com/o/r/issues/5#issuecomment-1", "viewerDidAuthor": false,
		}},
	}
	if obj := decode[map[string]any](t, got.stdout); !reflect.DeepEqual(obj, want) {
		t.Errorf("got  %v\nwant %v", obj, want)
	}
}

func TestIssueViewForHumans(t *testing.T) {
	githubRepo(t)
	api := issueAPI(t, data(`{"repository":{"issue":`+issueViewNode+`}}`))

	plain := run(t, opts{api: api.Server}, "issue", "view", "5")
	withComments := run(t, opts{api: api.Server}, "issue", "view", "5", "--comments")

	want := "title:\tIt crashes\nnumber:\t5\nstate:\tCLOSED\nstateReason:\tCOMPLETED\nauthor:\talice\n" +
		"url:\thttps://github.com/o/r/issues/5\nlabels:\tbug\nassignees:\t\nmilestone:\t\n--\nSteps\n1. run it\n"
	if plain.stdout != want {
		t.Errorf("got  %q\nwant %q", plain.stdout, want)
	}
	if !strings.HasPrefix(withComments.stdout, want) || !strings.HasSuffix(withComments.stdout, "\n\nFixed in #6\n") ||
		!strings.Contains(withComments.stdout, "author:\tbob\n") {
		t.Errorf("--comments stdout:\n%s", withComments.stdout)
	}
}

func TestIssueViewErrors(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		response string
		code     output.ExitCode
	}{
		{"missing issue", []string{"404"}, gqlError("NOT_FOUND"), output.NotFound},
		{"branch name", []string{"feat/x"}, "", output.Usage},
		{"pull request URL", []string{"https://github.com/o/r/pull/5"}, "", output.Usage},
		{"no argument", nil, "", output.Usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := issueAPI(t, tt.response)

			got := run(t, opts{api: api.Server}, append([]string{"issue", "view"}, tt.args...)...)

			if got.code != tt.code {
				t.Errorf("got %d %q, want %d", got.code, got.stderr, tt.code)
			}
			if tt.code == output.Usage && len(api.Calls()) != 0 {
				t.Errorf("got %d calls, want none", len(api.Calls()))
			}
		})
	}
}
