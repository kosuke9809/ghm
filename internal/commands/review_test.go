package commands_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func reviewThread(id string, resolved bool) string {
	return fmt.Sprintf(`{"id":%q,"path":"main.go","line":12,"isOutdated":false,"isResolved":%t,"comments":{"nodes":[`+
		`{"author":{"login":"rev"},"body":"Rename %s","createdAt":"2026-01-01T00:00:00Z","url":"https://github.com/o/r/pull/7#discussion_%s"}]}}`,
		id, resolved, id, id)
}

// threadsAPI answers the review threads of pull request 7 from threads, and
// the lookup of pull requests by head branch with pull request 7.
func threadsAPI(t *testing.T, threads ...string) *fakeGraphQL {
	return graphQL(t, func(c gqlCall) string {
		if strings.Contains(c.Query, "pullRequests(headRefName:") {
			return data(`{"repository":{"pullRequests":{"nodes":[{"number":7,"state":"OPEN"}]}}}`)
		}
		return data(`{"repository":{"pullRequest":{"reviewThreads":` + page(threads, c.Variables) + `}}}`)
	})
}

type threadRow struct {
	ID         string
	IsResolved bool
}

func threadIDs(t *testing.T, stdout string) []string {
	t.Helper()
	var ids []string
	for _, row := range decode[[]threadRow](t, stdout) {
		ids = append(ids, row.ID)
	}
	return ids
}

func TestReviewCommentsListsOnlyUnresolvedThreads(t *testing.T) {
	githubRepo(t)
	api := threadsAPI(t, reviewThread("T1", false), reviewThread("T2", true), reviewThread("T3", false))

	unresolved := run(t, opts{api: api.Server}, "review", "comments", "7", "--json", "id")
	all := run(t, opts{api: api.Server}, "review", "comments", "7", "--all", "--json", "id,isResolved")

	if got := threadIDs(t, unresolved.stdout); unresolved.code != output.OK || !reflect.DeepEqual(got, []string{"T1", "T3"}) {
		t.Errorf("default: got %d %v", unresolved.code, got)
	}
	want := []threadRow{{"T1", false}, {"T2", true}, {"T3", false}}
	if got := decode[[]threadRow](t, all.stdout); all.code != output.OK || !reflect.DeepEqual(got, want) {
		t.Errorf("--all: got %d %v", all.code, got)
	}
	if call := api.Calls()[0]; !strings.Contains(call.Query, "reviewThreads(") || call.Variables["number"] != 7.0 {
		t.Errorf("call = %v", call)
	}
}

func TestReviewCommentsPaginatesThreads(t *testing.T) {
	githubRepo(t)
	var threads []string
	for i := range 130 {
		threads = append(threads, reviewThread(fmt.Sprintf("T%d", i), i%2 == 1))
	}
	api := threadsAPI(t, threads...)

	got := run(t, opts{api: api.Server}, "review", "comments", "7", "--json", "id")

	if ids := threadIDs(t, got.stdout); got.code != output.OK || len(ids) != 65 || ids[64] != "T128" {
		t.Fatalf("got %d with %d threads", got.code, len(ids))
	}
	var pages [][]any
	for _, c := range api.Calls() {
		pages = append(pages, []any{c.Variables["first"], c.Variables["after"]})
	}
	if want := [][]any{{100.0, nil}, {100.0, "100"}}; !reflect.DeepEqual(pages, want) {
		t.Errorf("pages (first, after) = %v, want %v", pages, want)
	}
}

func TestReviewCommentsJSONFields(t *testing.T) {
	githubRepo(t)
	api := threadsAPI(t, `{"id":"T1","path":"a.go","line":null,"isOutdated":true,"isResolved":false,"comments":{"nodes":[`+
		`{"author":{"login":"rev"},"body":"Why?","createdAt":"2026-01-01T00:00:00Z","url":"https://github.com/o/r/pull/7#discussion_1"},`+
		`{"author":{"login":"alice"},"body":"Because.","createdAt":"2026-01-02T00:00:00Z","url":"https://github.com/o/r/pull/7#discussion_2"}]}}`)

	got := run(t, opts{api: api.Server}, "review", "comments", "7", "--json")

	want := []any{map[string]any{
		"id": "T1", "path": "a.go", "line": nil, "isOutdated": true, "isResolved": false,
		"url": "https://github.com/o/r/pull/7#discussion_1", "author": map[string]any{"login": "rev"}, "body": "Why?",
		"comments": []any{
			map[string]any{"author": map[string]any{"login": "rev"}, "body": "Why?", "createdAt": "2026-01-01T00:00:00Z", "url": "https://github.com/o/r/pull/7#discussion_1"},
			map[string]any{"author": map[string]any{"login": "alice"}, "body": "Because.", "createdAt": "2026-01-02T00:00:00Z", "url": "https://github.com/o/r/pull/7#discussion_2"},
		},
	}}
	if rows := decode[[]any](t, got.stdout); !reflect.DeepEqual(rows, want) {
		t.Errorf("got  %v\nwant %v", rows, want)
	}
}

func TestReviewCommentsTableForTheCurrentBranch(t *testing.T) {
	githubRepo(t, []string{"checkout", "-q", "-b", "feat/x"})
	api := threadsAPI(t, `{"id":"T1","path":"a.go","line":3,"isOutdated":false,"isResolved":false,"comments":{"nodes":[`+
		`{"author":{"login":"rev"},"body":"First line\nmore","createdAt":"2026-01-01T00:00:00Z","url":"u"}]}}`)

	got := run(t, opts{api: api.Server}, "review", "comments")

	for _, line := range []string{`ID\s+PATH\s+LINE\s+AUTHOR\s+BODY$`, `T1\s+a.go\s+3\s+rev\s+First line …$`} {
		if !matches(line, got.stdout) {
			t.Errorf("stdout lacks %q:\n%s", line, got.stdout)
		}
	}
	if calls := api.Calls(); len(calls) != 2 || calls[0].Variables["head"] != "feat/x" {
		t.Errorf("calls = %v", calls)
	}
}

func TestReviewCommentsForAMissingPullRequestExitsNotFound(t *testing.T) {
	githubRepo(t)
	api := graphQL(t, func(gqlCall) string { return gqlError("NOT_FOUND") })

	got := run(t, opts{api: api.Server}, "review", "comments", "999")

	if got.code != output.NotFound {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}
