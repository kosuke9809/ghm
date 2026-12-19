package commands_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func issueNodes(n int) []string {
	var nodes []string
	for i := 1; i <= n; i++ {
		nodes = append(nodes, fmt.Sprintf(`{"number":%d,"title":"Issue %d","state":"OPEN","updatedAt":"2026-01-0%dT00:00:00Z",`+
			`"labels":{"nodes":[{"id":"L1","name":"bug","description":"","color":"d73a4a"},{"id":"L2","name":"ui","description":"","color":"000000"}]},`+
			`"assignees":{"nodes":[]},"author":{"login":"alice","id":"U_1","name":"Alice"}}`, i, i, min(i, 9)))
	}
	return nodes
}

// issuesAPI answers the repository's issues connection from nodes, search
// from found, and a milestone lookup with milestone.
func issuesAPI(t *testing.T, nodes, found []string, milestone string) *fakeGraphQL {
	return graphQL(t, func(c gqlCall) string {
		switch {
		case strings.Contains(c.Query, "search("):
			return data(`{"search":` + page(found, c.Variables) + `}`)
		case strings.Contains(c.Query, "milestone(number:"):
			return data(`{"repository":{"milestone":` + milestone + `}}`)
		}
		return data(`{"repository":{"issues":` + page(nodes, c.Variables) + `}}`)
	})
}

func TestIssueListShowsTheTwentyNewestOpenByDefault(t *testing.T) {
	githubRepo(t)
	api := issuesAPI(t, issueNodes(25), nil, "")

	got := run(t, opts{api: api.Server}, "issue", "list", "--json", "number")

	if got.code != output.OK || !slices.Equal(numbers(t, got.stdout), sequence(1, 20)) {
		t.Fatalf("got %d %s %s", got.code, got.stdout, got.stderr)
	}
	calls := api.Calls()
	want := map[string]any{"owner": "o", "repo": "r", "states": []any{"OPEN"}, "first": 20.0, "after": nil}
	if len(calls) != 1 || !strings.Contains(calls[0].Query, "issues(") || !reflect.DeepEqual(calls[0].Variables, want) {
		t.Errorf("calls = %v", calls)
	}
}

func TestIssueListStateAndLimit(t *testing.T) {
	githubRepo(t)
	api := issuesAPI(t, issueNodes(130), nil, "")

	got := run(t, opts{api: api.Server}, "issue", "list", "--state", "all", "--limit", "120", "--json", "number")

	if !slices.Equal(numbers(t, got.stdout), sequence(1, 120)) {
		t.Fatalf("got %d %s %s", got.code, got.stdout, got.stderr)
	}
	calls := api.Calls()
	if len(calls) != 2 || !reflect.DeepEqual(calls[0].Variables["states"], []any{"OPEN", "CLOSED"}) || calls[1].Variables["first"] != 20.0 {
		t.Errorf("calls = %v", calls)
	}
}

func TestIssueListSearchesForFilters(t *testing.T) {
	tests := map[string]struct {
		args      []string
		milestone string
		want      []string
	}{
		"every filter": {
			[]string{"--assignee", "@me", "--author", "alice", "--mention", "bob", "--label", "bug", "--milestone", "The big 1.0", "--state", "closed", "--search", "crash"},
			"", []string{"assignee:@me", "author:alice", "mentions:bob", "label:bug", `milestone:"The big 1.0"`, "state:closed", "repo:o/r", "type:issue"},
		},
		"milestone number": {[]string{"--milestone", "3"}, `{"title":"v1.0 beta"}`, []string{`milestone:"v1.0 beta"`, "state:open"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			api := issuesAPI(t, nil, issueNodes(2), tt.milestone)

			got := run(t, opts{api: api.Server}, append([]string{"issue", "list", "--json", "number"}, tt.args...)...)

			if got.code != output.OK || !slices.Equal(numbers(t, got.stdout), []int{1, 2}) {
				t.Fatalf("got %d %s %s", got.code, got.stdout, got.stderr)
			}
			calls := api.Calls()
			search := calls[len(calls)-1]
			q, _ := search.Variables["q"].(string)
			if !strings.Contains(search.Query, "...on Issue") {
				t.Errorf("query = %s", search.Query)
			}
			for _, token := range tt.want {
				if !strings.Contains(q, token) {
					t.Errorf("q = %q, lacks %q", q, token)
				}
			}
			if tt.milestone != "" && calls[0].Variables["number"] != 3.0 {
				t.Errorf("milestone lookup = %v", calls[0].Variables)
			}
		})
	}
}

func TestIssueListMissingMilestoneNumberExitsNotFound(t *testing.T) {
	githubRepo(t)
	api := issuesAPI(t, nil, nil, "null")

	got := run(t, opts{api: api.Server}, "issue", "list", "--milestone", "42")

	if got.code != output.NotFound || len(api.Calls()) != 1 {
		t.Errorf("got %d with %d calls, stderr %q", got.code, len(api.Calls()), got.stderr)
	}
}

func TestIssueListJSONHasGHShapes(t *testing.T) {
	githubRepo(t)
	open := `{"number":1,"state":"OPEN","stateReason":null,"closedAt":null,"author":{"login":"github-actions"},"labels":{"nodes":[]},"assignees":{"nodes":[]},"milestone":null}`
	closed := `{"number":2,"state":"CLOSED","stateReason":"NOT_PLANNED","closedAt":"2026-01-02T00:00:00Z","author":{"login":"alice","id":"U_1","name":"Alice"},` +
		`"labels":{"nodes":[]},"assignees":{"nodes":[{"id":"U_2","databaseId":2,"login":"bob","name":"Bob"}]},` +
		`"milestone":{"number":4,"title":"v2","description":"Next","dueOn":"2027-01-01T00:00:00Z"}}`
	api := issuesAPI(t, []string{open, closed}, nil, "")

	got := run(t, opts{api: api.Server}, "issue", "list", "--json", "number,state,stateReason,closedAt,author,assignees,milestone")

	want := []any{
		map[string]any{"number": 1.0, "state": "OPEN", "stateReason": "", "closedAt": nil,
			"author": map[string]any{"is_bot": true, "login": "app/github-actions"}, "assignees": []any{}, "milestone": nil},
		map[string]any{"number": 2.0, "state": "CLOSED", "stateReason": "NOT_PLANNED", "closedAt": "2026-01-02T00:00:00Z",
			"author":    map[string]any{"id": "U_1", "is_bot": false, "login": "alice", "name": "Alice"},
			"assignees": []any{map[string]any{"id": "U_2", "databaseId": 2.0, "login": "bob", "name": "Bob"}},
			"milestone": map[string]any{"number": 4.0, "title": "v2", "description": "Next", "dueOn": "2027-01-01T00:00:00Z"}},
	}
	if rows := decode[[]any](t, got.stdout); !reflect.DeepEqual(rows, want) {
		t.Errorf("got  %v\nwant %v", rows, want)
	}
}

func TestIssueListTable(t *testing.T) {
	githubRepo(t)
	api := issuesAPI(t, issueNodes(1), nil, "")

	got := run(t, opts{api: api.Server}, "issue", "list")

	for _, line := range []string{`NUMBER\s+TITLE\s+STATE\s+LABELS\s+UPDATEDAT$`, `1\s+Issue 1\s+OPEN\s+bug, ui\s+2026-01-01T00:00:00Z$`} {
		if !matches(line, got.stdout) {
			t.Errorf("stdout lacks %q:\n%s", line, got.stdout)
		}
	}
}

func TestIssueListRejectsMergedState(t *testing.T) {
	githubRepo(t)
	api := issuesAPI(t, nil, nil, "")

	got := run(t, opts{api: api.Server}, "issue", "list", "--state", "merged")

	if got.code != output.Usage || len(api.Calls()) != 0 || !strings.Contains(got.stderr, "all, closed, open") {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}
