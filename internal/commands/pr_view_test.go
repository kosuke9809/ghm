package commands_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const prViewNode = `{"number":7,"title":"Fix the thing","state":"OPEN","url":"https://github.com/o/r/pull/7","body":"First line\nsecond line",` +
	`"isDraft":false,"baseRefName":"main","headRefName":"feat/x","author":{"login":"alice","id":"U_1","name":"Alice"},` +
	`"labels":{"nodes":[{"id":"L1","name":"bug","description":"","color":"d73a4a"}]},"assignees":{"nodes":[]},"milestone":null,` +
	`"reviewDecision":"REVIEW_REQUIRED","mergeable":"MERGEABLE","mergeStateStatus":"BLOCKED","additions":3,"deletions":1,"changedFiles":2,` +
	`"comments":{"nodes":[{"id":"IC_1","author":{"login":"bob"},"authorAssociation":"MEMBER","body":"Looks good","createdAt":"2026-01-01T00:00:00Z",` +
	`"includesCreatedEdit":false,"isMinimized":false,"minimizedReason":null,` +
	`"reactionGroups":[{"content":"THUMBS_UP","users":{"totalCount":1}},{"content":"HEART","users":{"totalCount":0}}],` +
	`"url":"https://github.com/o/r/pull/7#issuecomment-1","viewerDidAuthor":false}]},` +
	`"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":{"nodes":[` +
	`{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-01-01T00:00:00Z","completedAt":"2026-01-01T00:01:00Z",` +
	`"detailsUrl":"https://ci.example/test","checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"name":"CI"}}},"isRequired":true},` +
	`{"__typename":"CheckRun","name":"lint","status":"IN_PROGRESS","conclusion":null,"startedAt":"2026-01-01T00:00:00Z","completedAt":null,` +
	`"detailsUrl":"https://ci.example/lint","checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"name":"CI"}}},"isRequired":false},` +
	`{"__typename":"StatusContext","context":"ci/external","state":"FAILURE","targetUrl":"https://ci.example/ext","description":"broke",` +
	`"createdAt":"2026-01-01T00:02:00Z","isRequired":true}]}}}}]}}`

// prAPI answers the lookup of pull requests by head branch with branchPRs,
// and any query for one pull request with node.
func prAPI(t *testing.T, branchPRs, node string) *fakeGraphQL {
	return graphQL(t, func(c gqlCall) string {
		if strings.Contains(c.Query, "pullRequests(headRefName:") {
			return data(`{"repository":{"pullRequests":{"nodes":` + branchPRs + `}}}`)
		}
		return data(`{"repository":{"pullRequest":` + node + `}}`)
	})
}

func TestPRViewFindsThePullRequest(t *testing.T) {
	tests := []struct {
		name      string
		git       [][]string
		args      []string
		branchPRs string
		head      string
		want      map[string]any
	}{
		{"number", nil, []string{"7"}, "", "", map[string]any{"owner": "o", "repo": "r", "number": 7.0}},
		{"number with a hash", nil, []string{"#7"}, "", "", map[string]any{"owner": "o", "repo": "r", "number": 7.0}},
		{"URL names the repository", nil, []string{"https://github.com/up/other/pull/9/files"}, "", "", map[string]any{"owner": "up", "repo": "other", "number": 9.0}},
		{"branch prefers the open one", nil, []string{"feat/x"}, `[{"number":3,"state":"CLOSED"},{"number":5,"state":"OPEN"}]`, "feat/x",
			map[string]any{"owner": "o", "repo": "r", "number": 5.0}},
		{"branch falls back to the newest", nil, []string{"feat/x"}, `[{"number":4,"state":"MERGED"},{"number":2,"state":"CLOSED"}]`, "feat/x",
			map[string]any{"owner": "o", "repo": "r", "number": 4.0}},
		{"current branch", [][]string{{"checkout", "-q", "-b", "feat/y"}}, nil, `[{"number":6,"state":"OPEN"}]`, "feat/y",
			map[string]any{"owner": "o", "repo": "r", "number": 6.0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t, tt.git...)
			api := prAPI(t, tt.branchPRs, prViewNode)

			got := run(t, opts{api: api.Server}, append([]string{"pr", "view", "--json", "number"}, tt.args...)...)

			if got.code != output.OK {
				t.Fatalf("got %d %s", got.code, got.stderr)
			}
			calls := api.Calls()
			if tt.head != "" {
				if len(calls) != 2 || calls[0].Variables["head"] != tt.head {
					t.Fatalf("calls = %v, want a lookup of %q first", calls, tt.head)
				}
				calls = calls[1:]
			}
			if len(calls) != 1 || !strings.Contains(calls[0].Query, "pullRequest(number:$number)") {
				t.Fatalf("calls = %v", calls)
			}
			if !reflect.DeepEqual(calls[0].Variables, tt.want) {
				t.Errorf("variables = %v, want %v", calls[0].Variables, tt.want)
			}
		})
	}
}

// Branches like these come from pr checkout. They can have another name than
// the pull request's branch, which other forks can have too.
func TestPRViewFollowsWhereGitPushesTheCurrentBranch(t *testing.T) {
	const branchPRs = `[{"number":9,"state":"OPEN","headRepositoryOwner":{"login":"bob"}},{"number":8,"state":"OPEN","headRepositoryOwner":null},` +
		`{"number":7,"state":"OPEN","headRepositoryOwner":{"login":"Alice"}}]`
	tests := []struct {
		name                      string
		remote, pushRemote, merge string
		// head is the branch to look up, "" when the merge ref has the number.
		head string
		want float64
	}{
		{"fork by URL", "https://github.com/alice/r.git", "https://github.com/alice/r.git", "refs/heads/main", "main", 7},
		{"fork by remote", "al", "al", "refs/heads/main", "main", 7},
		{"pull request ref", "origin", "origin", "refs/pull/12/head", "", 12},
		{"pull request ref of another repository", "al", "al", "refs/pull/12/head", "refs/pull/12/head", 7},
		{"push to a fork, pull from the base", "origin", "al", "refs/heads/main", "review", 7},
		{"tracks what it was started from", "origin", "", "refs/heads/main", "review", 9},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t, []string{"remote", "add", "al", "https://github.com/alice/r.git"}, []string{"config", "ghm.base-repo", "o/r"},
				[]string{"checkout", "-q", "-b", "review"}, []string{"config", "branch.review.remote", tt.remote}, []string{"config", "branch.review.merge", tt.merge})
			if tt.pushRemote != "" {
				gitOut(t, "config", "branch.review.pushRemote", tt.pushRemote)
			}
			api := prAPI(t, branchPRs, prViewNode)

			got := run(t, opts{api: api.Server}, "pr", "view", "--json", "number")

			if got.code != output.OK {
				t.Fatalf("got %d %s", got.code, got.stderr)
			}
			calls := api.Calls()
			if n := calls[len(calls)-1].Variables["number"]; n != tt.want {
				t.Errorf("found #%v, want #%v", n, tt.want)
			}
			if tt.head == "" && len(calls) != 1 || tt.head != "" && calls[0].Variables["head"] != tt.head {
				t.Errorf("calls = %v, want a lookup of %q", calls, tt.head)
			}
		})
	}
}

func TestPRViewWithoutAPullRequestForTheBranchExitsNotFound(t *testing.T) {
	githubRepo(t, []string{"checkout", "-q", "-b", "lonely"})
	api := prAPI(t, `[]`, "null")

	got := run(t, opts{api: api.Server}, "pr", "view")

	if got.code != output.NotFound || !strings.Contains(got.stderr, `branch "lonely"`) || !strings.Contains(got.stderr, "hint: ") {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
	if n := len(api.Calls()); n != 1 {
		t.Errorf("got %d calls, want only the lookup", n)
	}
}

func TestPRViewOnDetachedHeadIsUsageError(t *testing.T) {
	githubRepo(t,
		[]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
		[]string{"checkout", "-q", "--detach"},
	)
	api := prAPI(t, `[]`, "null")

	got := run(t, opts{api: api.Server}, "pr", "view", "--json")

	if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "detached_head" || e["hint"] == "" {
		t.Errorf("got %d %v", got.code, e)
	}
	if n := len(api.Calls()); n != 0 {
		t.Errorf("got %d calls, want none", n)
	}
}

func TestPRViewJSONIsOneObjectWithGHShapes(t *testing.T) {
	githubRepo(t)
	api := prAPI(t, "", prViewNode)

	got := run(t, opts{api: api.Server}, "pr", "view", "7", "--json", "number,title,author,statusCheckRollup,comments")

	want := map[string]any{
		"number": 7.0,
		"title":  "Fix the thing",
		"author": map[string]any{"id": "U_1", "is_bot": false, "login": "alice", "name": "Alice"},
		"statusCheckRollup": []any{
			map[string]any{"__typename": "CheckRun", "name": "test", "workflowName": "CI", "status": "COMPLETED", "conclusion": "SUCCESS",
				"startedAt": "2026-01-01T00:00:00Z", "completedAt": "2026-01-01T00:01:00Z", "detailsUrl": "https://ci.example/test"},
			map[string]any{"__typename": "CheckRun", "name": "lint", "workflowName": "CI", "status": "IN_PROGRESS", "conclusion": "",
				"startedAt": "2026-01-01T00:00:00Z", "completedAt": "0001-01-01T00:00:00Z", "detailsUrl": "https://ci.example/lint"},
			map[string]any{"__typename": "StatusContext", "context": "ci/external", "state": "FAILURE", "targetUrl": "https://ci.example/ext",
				"startedAt": "2026-01-01T00:02:00Z"},
		},
		"comments": []any{map[string]any{
			"id": "IC_1", "author": map[string]any{"login": "bob"}, "authorAssociation": "MEMBER", "body": "Looks good",
			"createdAt": "2026-01-01T00:00:00Z", "includesCreatedEdit": false, "isMinimized": false, "minimizedReason": "",
			"reactionGroups": []any{map[string]any{"content": "THUMBS_UP", "users": map[string]any{"totalCount": 1.0}}},
			"url":            "https://github.com/o/r/pull/7#issuecomment-1", "viewerDidAuthor": false,
		}},
	}
	if obj := decode[map[string]any](t, got.stdout); !reflect.DeepEqual(obj, want) {
		t.Errorf("got  %v\nwant %v", obj, want)
	}
}

func TestPRViewForHumansShowsMergeability(t *testing.T) {
	githubRepo(t)
	api := prAPI(t, "", prViewNode)

	plain := run(t, opts{api: api.Server}, "pr", "view", "7")
	withComments := run(t, opts{api: api.Server}, "pr", "view", "7", "--comments")

	for _, line := range []string{
		"title:\tFix the thing", "author:\talice", "labels:\tbug", "milestone:\t",
		"reviewDecision:\tREVIEW_REQUIRED", "mergeable:\tMERGEABLE", "mergeStateStatus:\tBLOCKED",
		"checks:\t1 pass, 1 fail, 1 pending", "required checks:\t1 pass, 1 fail",
	} {
		if !strings.Contains(plain.stdout, line+"\n") {
			t.Errorf("stdout lacks %q:\n%s", line, plain.stdout)
		}
	}
	if !strings.HasSuffix(plain.stdout, "--\nFirst line\nsecond line\n") {
		t.Errorf("stdout does not end with the body:\n%s", plain.stdout)
	}
	if strings.Contains(plain.stdout, "Looks good") {
		t.Errorf("comments shown without --comments:\n%s", plain.stdout)
	}
	if !strings.HasSuffix(withComments.stdout, "second line\n--\nauthor:\tbob\ncreatedAt:\t2026-01-01T00:00:00Z\nurl:\thttps://github.com/o/r/pull/7#issuecomment-1\n\nLooks good\n") {
		t.Errorf("--comments stdout:\n%s", withComments.stdout)
	}
}

func TestPRViewWebOpensTheBrowser(t *testing.T) {
	githubRepo(t)
	api := prAPI(t, "", prViewNode)
	var opened []string

	got := run(t, opts{api: api.Server, browse: func(u string) error { opened = append(opened, u); return nil }}, "pr", "view", "7", "--web")

	if got.code != output.OK || got.stdout != "" || !reflect.DeepEqual(opened, []string{"https://github.com/o/r/pull/7"}) {
		t.Errorf("got %d %q, opened %v", got.code, got.stdout, opened)
	}
	if n := len(api.Calls()); n != 0 {
		t.Errorf("got %d calls, want none", n)
	}
}

func TestPRViewErrors(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		response string
		code     output.ExitCode
	}{
		{"missing pull request", []string{"999"}, gqlError("NOT_FOUND"), output.NotFound},
		{"forbidden", []string{"7"}, gqlError("FORBIDDEN"), output.Forbidden},
		{"issue URL", []string{"https://github.com/o/r/issues/7"}, "", output.Usage},
		{"other host", []string{"https://example.com/o/r/pull/7"}, "", output.Usage},
		{"two arguments", []string{"7", "8"}, "", output.Usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := graphQL(t, func(gqlCall) string { return tt.response })

			got := run(t, opts{api: api.Server}, append([]string{"pr", "view"}, tt.args...)...)

			if got.code != tt.code {
				t.Errorf("got %d %q, want %d", got.code, got.stderr, tt.code)
			}
			assertNoSecret(t, got)
		})
	}
}
