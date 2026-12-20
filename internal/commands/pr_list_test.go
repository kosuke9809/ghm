package commands_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func prNode(n int) string {
	return fmt.Sprintf(`{"number":%d,"title":"PR %d","state":"OPEN","headRefName":"b%d",`+
		`"author":{"login":"alice","id":"U_1","name":"Alice"},"labels":{"nodes":[]},"assignees":{"nodes":[]},"milestone":null}`, n, n, n)
}

func prNodes(n int) []string {
	var nodes []string
	for i := 1; i <= n; i++ {
		nodes = append(nodes, prNode(i))
	}
	return nodes
}

// pullRequestsAPI answers the repository's pullRequests connection from nodes
// and search from found.
func pullRequestsAPI(t *testing.T, nodes, found []string) *fakeGraphQL {
	return graphQL(t, func(c gqlCall) string {
		if strings.Contains(c.Query, "search(") {
			return data(`{"search":` + page(found, c.Variables) + `}`)
		}
		return data(`{"repository":{"pullRequests":` + page(nodes, c.Variables) + `}}`)
	})
}

func TestPRListShowsTheTwentyNewestOpenByDefault(t *testing.T) {
	githubRepo(t)
	api := pullRequestsAPI(t, prNodes(45), nil)

	got := run(t, opts{api: api.Server}, "pr", "list", "--json", "number")

	if got.code != output.OK || !slices.Equal(numbers(t, got.stdout), sequence(1, 20)) {
		t.Fatalf("got %d %s %s", got.code, got.stdout, got.stderr)
	}
	calls := api.Calls()
	if len(calls) != 1 || !strings.Contains(calls[0].Query, "pullRequests(") {
		t.Fatalf("calls = %v", calls)
	}
	want := map[string]any{"owner": "o", "repo": "r", "states": []any{"OPEN"}, "base": nil, "head": nil, "first": 20.0, "after": nil}
	if !reflect.DeepEqual(calls[0].Variables, want) {
		t.Errorf("variables = %v, want %v", calls[0].Variables, want)
	}
	assertNoSecret(t, got)
}

func TestPRListLimitPaginates(t *testing.T) {
	githubRepo(t)
	api := pullRequestsAPI(t, prNodes(230), nil)

	got := run(t, opts{api: api.Server}, "pr", "list", "--limit", "150", "--json", "number")

	if !slices.Equal(numbers(t, got.stdout), sequence(1, 150)) {
		t.Fatalf("got %d %s %s", got.code, got.stdout, got.stderr)
	}
	var pages [][]any
	for _, c := range api.Calls() {
		pages = append(pages, []any{c.Variables["first"], c.Variables["after"]})
	}
	if want := [][]any{{100.0, nil}, {50.0, "100"}}; !reflect.DeepEqual(pages, want) {
		t.Errorf("pages (first, after) = %v, want %v", pages, want)
	}
}

func TestPRListFiltersStateBaseAndHeadInTheRepository(t *testing.T) {
	githubRepo(t)
	api := pullRequestsAPI(t, prNodes(1), nil)

	got := run(t, opts{api: api.Server}, "pr", "list", "--state", "closed", "--base", "main", "--head", "feat")

	vars := api.Calls()[0].Variables
	if got.code != output.OK || !reflect.DeepEqual(vars["states"], []any{"CLOSED", "MERGED"}) || vars["base"] != "main" || vars["head"] != "feat" {
		t.Errorf("got %d, variables %v", got.code, vars)
	}
}

func TestPRListSearchesForAuthorAssigneeLabelAndQuery(t *testing.T) {
	tests := map[string]struct {
		args       []string
		want, deny []string
	}{
		"every filter": {
			[]string{"--author", "@me", "--assignee", "bob", "--label", "bug", "--label", "priority 1", "--state", "merged", "--base", "main", "--search", "fix in:title"},
			[]string{"author:@me", "assignee:bob", "label:bug", `label:"priority 1"`, "is:merged", "base:main", "repo:o/r", "type:pr"},
			[]string{"state:"},
		},
		"open by default": {[]string{"--author", "alice"}, []string{"author:alice", "state:open", "repo:o/r", "type:pr"}, []string{"is:merged"}},
		"a newline stays in its value": {
			[]string{"--author", "alice\nis:merged"}, []string{`author:"alice\nis:merged"`}, []string{"\n"},
		},
		"all states": {[]string{"--label", "bug", "--state", "all"}, []string{"label:bug"}, []string{"state:", "is:merged"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			api := pullRequestsAPI(t, nil, prNodes(3))

			got := run(t, opts{api: api.Server}, append([]string{"pr", "list", "--json", "number"}, tt.args...)...)

			if got.code != output.OK || !slices.Equal(numbers(t, got.stdout), []int{1, 2, 3}) {
				t.Fatalf("got %d %s %s", got.code, got.stdout, got.stderr)
			}
			call := api.Calls()[0]
			q, _ := call.Variables["q"].(string)
			if !strings.Contains(call.Query, "search(") || !strings.Contains(call.Query, "...on PullRequest") {
				t.Errorf("query = %s", call.Query)
			}
			for _, token := range tt.want {
				if !strings.Contains(q, token) {
					t.Errorf("q = %q, lacks %q", q, token)
				}
			}
			for _, token := range tt.deny {
				if strings.Contains(q, token) {
					t.Errorf("q = %q, has %q", q, token)
				}
			}
		})
	}
}

func TestPRListSearchKeepsTheQueryFirst(t *testing.T) {
	githubRepo(t)
	api := pullRequestsAPI(t, nil, nil)

	run(t, opts{api: api.Server}, "pr", "list", "--search", "fix in:title")

	if q := api.Calls()[0].Variables["q"].(string); !strings.HasPrefix(q, "fix in:title ") {
		t.Errorf("q = %q", q)
	}
}

func TestPRListJSONHasGHShapes(t *testing.T) {
	githubRepo(t)
	node := `{"number":7,"title":"Fix","state":"MERGED","isDraft":false,"reviewDecision":null,"closedAt":"2026-01-02T00:00:00Z","mergedAt":"2026-01-02T00:00:00Z",` +
		`"author":{"login":"alice","id":"U_1","name":"Alice"},` +
		`"labels":{"nodes":[{"id":"LA_1","name":"bug","description":"Something is wrong","color":"d73a4a"}]},` +
		`"assignees":{"nodes":[{"id":"U_2","databaseId":2,"login":"bob","name":"Bob"}]},` +
		`"milestone":{"number":1,"title":"v1","description":"","dueOn":null}}`
	bot := `{"number":8,"title":"Bump","state":"OPEN","closedAt":null,"mergedAt":null,"author":{"login":"dependabot"},"labels":{"nodes":[]},"assignees":{"nodes":[]},"milestone":null}`
	api := pullRequestsAPI(t, []string{node, bot}, nil)

	got := run(t, opts{api: api.Server}, "pr", "list", "--json", "number,author,labels,assignees,milestone,closedAt,mergedAt,isDraft,reviewDecision")

	want := []any{
		map[string]any{
			"number": 7.0, "isDraft": false, "reviewDecision": "", "closedAt": "2026-01-02T00:00:00Z", "mergedAt": "2026-01-02T00:00:00Z",
			"author":    map[string]any{"id": "U_1", "is_bot": false, "login": "alice", "name": "Alice"},
			"labels":    []any{map[string]any{"id": "LA_1", "name": "bug", "description": "Something is wrong", "color": "d73a4a"}},
			"assignees": []any{map[string]any{"id": "U_2", "databaseId": 2.0, "login": "bob", "name": "Bob"}},
			"milestone": map[string]any{"number": 1.0, "title": "v1", "description": "", "dueOn": nil},
		},
		map[string]any{
			"number": 8.0, "isDraft": false, "reviewDecision": "", "closedAt": nil, "mergedAt": nil,
			"author":    map[string]any{"is_bot": true, "login": "app/dependabot"},
			"labels":    []any{},
			"assignees": []any{},
			"milestone": nil,
		},
	}
	if rows := decode[[]any](t, got.stdout); !reflect.DeepEqual(rows, want) {
		t.Errorf("got  %v\nwant %v", rows, want)
	}
}

func TestPRListTable(t *testing.T) {
	githubRepo(t)
	api := pullRequestsAPI(t, prNodes(2), nil)

	got := run(t, opts{api: api.Server}, "pr", "list")

	for _, line := range []string{`NUMBER\s+TITLE\s+HEADREFNAME\s+STATE$`, `1\s+PR 1\s+b1\s+OPEN$`, `2\s+PR 2\s+b2\s+OPEN$`} {
		if !matches(line, got.stdout) {
			t.Errorf("stdout lacks %q:\n%s", line, got.stdout)
		}
	}
}

func TestPRListRejectsBadFlags(t *testing.T) {
	for name, args := range map[string][]string{
		"state":    {"--state", "draft"},
		"limit":    {"--limit", "0"},
		"argument": {"7"},
	} {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			api := pullRequestsAPI(t, nil, nil)

			got := run(t, opts{api: api.Server}, append([]string{"pr", "list"}, args...)...)

			if got.code != output.Usage || len(api.Calls()) != 0 {
				t.Errorf("got %d with %d calls, stderr %q", got.code, len(api.Calls()), got.stderr)
			}
		})
	}
}

func TestPRListMissingRepositoryExitsNotFound(t *testing.T) {
	githubRepo(t)
	api := graphQL(t, func(gqlCall) string { return gqlError("NOT_FOUND") })

	got := run(t, opts{api: api.Server}, "pr", "list", "--json")

	e := jsonError(t, got.stderr)
	if got.code != output.NotFound || e["kind"] != "not_found" || e["message"] != "GraphQL said NOT_FOUND" {
		t.Errorf("got %d %v", got.code, e)
	}
}
