package commands_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/output"
)

// searchAPI answers a search with items, in pages as GitHub does, and says
// that total results match.
func searchAPI(t *testing.T, total int, items ...string) *fakeREST {
	t.Helper()
	f := &fakeREST{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, restCall{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone()})
		f.mu.Unlock()
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		start, end := min((page-1)*size, len(items)), min(page*size, len(items))
		if end < len(items) {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=%d>; rel="next"`, r.Host, r.URL.Path, page+1))
		}
		fmt.Fprintf(w, `{"total_count":%d,"incomplete_results":false,"items":[%s]}`, total, strings.Join(items[start:end], ","))
	}))
	t.Cleanup(f.Close)
	return f
}

func searchItems(n int) []string {
	var items []string
	for i := 1; i <= n; i++ {
		items = append(items, fmt.Sprintf(`{"number":%d}`, i))
	}
	return items
}

// outsideGit moves the test to a directory that is in no git repository, with
// a credential helper that returns the test secret.
func outsideGit(t *testing.T) { authtest.Git(t, authtest.Helper(secret)) }

func queryOf(t *testing.T, c restCall) url.Values {
	t.Helper()
	q, err := url.ParseQuery(c.Query)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// The queries here are the ones gh 2.98.0 sends for the same arguments, with
// the terms in another order.
func TestSearchBuildsGHsQuery(t *testing.T) {
	tests := map[string]struct {
		args []string
		want string
	}{
		"keywords":                     {[]string{"prs", "fix", "bug"}, `( fix bug ) type:pr`},
		"a phrase":                     {[]string{"issues", "broken feature"}, `( "broken feature" ) type:issue`},
		"quotes in a phrase":           {[]string{"issues", `say "hi" now`}, `( "say \"hi\" now" ) type:issue`},
		"qualifiers in one argument":   {[]string{"issues", "crash is:open"}, `( crash is:open ) type:issue`},
		"a hyphen in a phrase":         {[]string{"prs", "--", "-two words"}, `( "-two words" ) type:pr`},
		"a qualifier left out":         {[]string{"prs", "--", "-label:bug"}, `( -label:bug ) type:pr`},
		"a qualifier with a phrase":    {[]string{"prs", "label:big bug"}, `( label:"big bug" ) type:pr`},
		"a line break in a keyword":    {[]string{"prs", "a\nb"}, `( "a\nb" ) type:pr`},
		"OR stays among the keywords":  {[]string{"prs", "a", "OR", "b", "--author", "me"}, `( a OR b ) author:me type:pr`},
		"no keywords":                  {[]string{"prs", "--author", "@me"}, `author:@me type:pr`},
		"a qualifier in a flag":        {[]string{"prs", "--author", "alice is:merged"}, `author:"alice is:merged" type:pr`},
		"a quote in a flag":            {[]string{"prs", "--milestone", `v1" is:merged`}, `milestone:"v1\" is:merged" type:pr`},
		"a tab in a flag":              {[]string{"prs", "--head", "a\tis:merged"}, `head:"a\tis:merged" type:pr`},
		"a hyphen in a flag":           {[]string{"prs", "--label", "-bug"}, `label:-bug type:pr`},
		"a colon in a flag":            {[]string{"prs", "--label", "area:cli"}, `label:area:cli type:pr`},
		"several labels":               {[]string{"issues", "--label", "bug,help wanted", "--label", "p1"}, `label:bug label:"help wanted" label:p1 type:issue`},
		"several repositories":         {[]string{"issues", "-R", "a/b", "-R", "c/d", "--owner", "x,y"}, `(user:x OR user:y) (repo:a/b OR repo:c/d) type:issue`},
		"an app":                       {[]string{"prs", "--app", "dependabot"}, `author:app/dependabot type:pr`},
		"a person asked to review":     {[]string{"prs", "--review-requested", "@me"}, `review-requested:@me type:pr`},
		"a team asked to review":       {[]string{"prs", "--review-requested", "o/team"}, `team-review-requested:o/team type:pr`},
		"pull request flags":           {[]string{"prs", "-B", "main", "--checks", "failure", "--merged-at", ">2026-01-01", "--draft=false", "--merged"}, `base:main status:failure merged:>2026-01-01 draft:false is:merged type:pr`},
		"switches":                     {[]string{"issues", "--archived=false", "--locked", "--no-assignee", "--no-label=false"}, `archived:false is:locked no:assignee type:issue`},
		"pull requests and issues":     {[]string{"issues", "readme", "--include-prs"}, `readme`},
		"code in several repositories": {[]string{"code", "two words", "-R", "a/b", "-R", "c/d", "--filename", "go.mod"}, `"two words" repo:a/b repo:c/d filename:go.mod`},
		// gh asks for is:public and is:internal at once, which nothing is.
		"visibilities": {[]string{"prs", "--visibility", "public,internal"}, `(is:public OR is:internal) type:pr`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			outsideGit(t)
			api := searchAPI(t, 0)

			got := run(t, opts{api: api.Server}, append([]string{"search", tt.args[0], "--json"}, tt.args[1:]...)...)

			calls := api.Calls()
			if got.code != output.OK || got.stdout != "[]\n" || len(calls) != 1 {
				t.Fatalf("got %d %q %q with %d calls", got.code, got.stdout, got.stderr, len(calls))
			}
			if q := queryOf(t, calls[0]).Get("q"); q != tt.want {
				t.Errorf("q    = %s\nwant = %s", q, tt.want)
			}
		})
	}
}

func TestSearchSendsSortOrderAndType(t *testing.T) {
	tests := map[string]struct {
		args []string
		path string
		want url.Values
	}{
		"prs": {[]string{"prs", "x", "--sort", "reactions-+1", "--order", "asc"}, "/search/issues",
			url.Values{"q": {"( x ) type:pr"}, "sort": {"reactions-+1"}, "order": {"asc"}, "advanced_search": {"true"}, "page": {"1"}, "per_page": {"20"}}},
		"issues by meaning": {[]string{"issues", "x", "--search-type", "semantic", "-L", "5"}, "/search/issues",
			url.Values{"q": {"( x ) type:issue"}, "search_type": {"semantic"}, "advanced_search": {"true"}, "page": {"1"}, "per_page": {"5"}}},
		"code": {[]string{"code", "x"}, "/search/code", url.Values{"q": {"x"}, "page": {"1"}, "per_page": {"20"}}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			outsideGit(t)
			api := searchAPI(t, 0)

			run(t, opts{api: api.Server}, append([]string{"search"}, tt.args...)...)

			call := api.Calls()[0]
			if q := queryOf(t, call); call.Path != tt.path || !reflect.DeepEqual(q, tt.want) {
				t.Errorf("got %s %v, want %s %v", call.Path, q, tt.path, tt.want)
			}
		})
	}
}

func TestSearchLimitPaginates(t *testing.T) {
	outsideGit(t)
	api := searchAPI(t, 230, searchItems(230)...)

	got := run(t, opts{api: api.Server}, "search", "prs", "x", "--limit", "150", "--json", "number")

	if !slices.Equal(numbers(t, got.stdout), sequence(1, 150)) || got.stderr != "" {
		t.Fatalf("got %d %s %s", got.code, got.stdout, got.stderr)
	}
	var pages []string
	for _, c := range api.Calls() {
		pages = append(pages, queryOf(t, c).Get("page")+" of "+queryOf(t, c).Get("per_page"))
	}
	if want := []string{"1 of 100", "2 of 100"}; !slices.Equal(pages, want) {
		t.Errorf("pages = %v, want %v", pages, want)
	}
}

func TestSearchWarnsAboutResultsItCannotShow(t *testing.T) {
	t.Run("more than GitHub returns", func(t *testing.T) {
		outsideGit(t)
		api := searchAPI(t, 4321, searchItems(997)...)

		got := run(t, opts{api: api.Server}, "search", "issues", "x", "--limit", "1000", "--json", "number")

		if len(numbers(t, got.stdout)) != 997 || !strings.Contains(got.stderr, "997 of 4321 results") {
			t.Errorf("got %d, stderr %q", got.code, got.stderr)
		}
	})
	t.Run("a search that ran out of time", func(t *testing.T) {
		outsideGit(t)
		api := restAPI(t, map[string]route{"GET /search/code": reply(http.StatusOK, `{"total_count":0,"incomplete_results":true,"items":[]}`)})

		got := run(t, opts{api: api.Server}, "search", "code", "x", "--json")

		if got.code != output.OK || got.stdout != "[]\n" || !strings.Contains(got.stderr, "results may be missing") {
			t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
		}
	})
}

func TestSearchShowsTheTotalToATerminalOnly(t *testing.T) {
	outsideGit(t)
	api := searchAPI(t, 45, searchItems(45)...)

	terminal := run(t, opts{api: api.Server, errTerminal: true}, "search", "prs", "x")
	agent := run(t, opts{api: api.Server}, "search", "prs", "x")

	if terminal.stderr != "Showing 20 of 45 pull requests\n" || agent.stderr != "" || agent.stdout != terminal.stdout {
		t.Errorf("stderr on a terminal %q, elsewhere %q", terminal.stderr, agent.stderr)
	}
}

func TestSearchRejectsBadFlagsWithoutARequest(t *testing.T) {
	for name, args := range map[string][]string{
		"nothing to search for":      {"prs"},
		"limit 0":                    {"prs", "x", "--limit", "0"},
		"limit over GitHub's":        {"code", "x", "--limit", "1001"},
		"state":                      {"prs", "x", "--state", "merged"},
		"sort":                       {"issues", "x", "--sort", "stars"},
		"order":                      {"issues", "x", "--order", "up"},
		"match":                      {"code", "x", "--match", "file,title"},
		"repository":                 {"issues", "x", "-R", "cli"},
		"author and app":             {"prs", "--author", "a", "--app", "b"},
		"search type":                {"issues", "x", "--search-type", "fuzzy"},
		"sort by meaning":            {"issues", "x", "--search-type", "semantic", "--sort", "updated"},
		"over 100 by meaning":        {"issues", "x", "--search-type", "hybrid", "--limit", "101"},
		"a hyphen without --":        {"prs", "-label:bug"},
		"an unknown field in --json": {"prs", "x", "--json", "number,titel"},
	} {
		t.Run(name, func(t *testing.T) {
			outsideGit(t)
			api := searchAPI(t, 0)

			got := run(t, opts{api: api.Server}, append([]string{"search"}, args...)...)

			if got.code != output.Usage || got.stderr == "" || len(api.Calls()) != 0 {
				t.Errorf("got %d with %d calls, stderr %q", got.code, len(api.Calls()), got.stderr)
			}
		})
	}
}

func TestSearchRateLimitNamesSearchsOwnLimit(t *testing.T) {
	outsideGit(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range map[string]string{"Limit": "30", "Remaining": "0", "Reset": "1700000000", "Resource": "search"} {
			w.Header().Set("X-RateLimit-"+k, v)
		}
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
	}))
	t.Cleanup(api.Close)

	got := run(t, opts{api: api}, "search", "prs", "x", "--json")

	e := jsonError(t, got.stderr)
	if got.code != output.RateLimited || e["kind"] != "rate_limited" || e["limit"] != 30.0 || e["reset"] != "2023-11-14T22:13:20Z" {
		t.Errorf("got %d %v", got.code, e)
	}
	if hint, _ := e["hint"].(string); !strings.Contains(hint, "30 requests a minute") || !strings.Contains(hint, "2023-11-14T22:13:20Z") {
		t.Errorf("hint = %q", hint)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q", got.stdout)
	}
	assertNoSecret(t, got)
}

const (
	searchedPR = `{"number":7,"title":"Fix\tit","state":"closed","node_id":"PR_1","html_url":"https://github.com/o/r/pull/7","body":null,` +
		`"repository_url":"https://api.github.com/repos/o/r","author_association":"MEMBER","comments":3,"locked":true,"draft":false,` +
		`"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-03T00:00:00Z","closed_at":"2026-01-02T00:00:00Z",` +
		`"pull_request":{"html_url":"https://github.com/o/r/pull/7","url":"https://api.github.com/repos/o/r/pulls/7","merged_at":"2026-01-02T00:00:00Z"},` +
		`"user":{"login":"alice","node_id":"U_1","type":"User","html_url":"https://github.com/alice"},` +
		`"assignees":[{"login":"bob","node_id":"U_2","type":"User","html_url":"https://github.com/bob"}],` +
		`"labels":[{"id":1,"node_id":"LA_1","name":"bug","description":null,"color":"d73a4a"}]}`
	searchedIssue = `{"number":8,"title":"Broken","state":"open","node_id":"I_1","html_url":"https://github.com/o/r/issues/8","body":"It broke.",` +
		`"repository_url":"https://api.github.com/repos/o/r","author_association":"NONE","comments":0,"locked":false,` +
		`"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-04T00:00:00Z","closed_at":null,` +
		`"user":{"login":"dependabot[bot]","node_id":"BOT_1","type":"Bot","html_url":"https://github.com/apps/dependabot"},"assignees":[],"labels":[]}`
)

func TestSearchPRsJSONHasGHShapes(t *testing.T) {
	outsideGit(t)
	api := searchAPI(t, 1, searchedPR)

	got := run(t, opts{api: api.Server}, "search", "prs", "fix", "--json")

	user := func(id, login string) map[string]any {
		return map[string]any{"id": id, "is_bot": false, "login": login, "type": "User", "url": "https://github.com/" + login}
	}
	want := []any{map[string]any{
		"number": 7.0, "title": "Fix\tit", "state": "merged", "id": "PR_1", "url": "https://github.com/o/r/pull/7", "body": "",
		"repository": map[string]any{"name": "r", "nameWithOwner": "o/r"}, "authorAssociation": "MEMBER",
		"author": user("U_1", "alice"), "assignees": []any{user("U_2", "bob")},
		"labels":        []any{map[string]any{"id": "LA_1", "name": "bug", "description": "", "color": "d73a4a"}},
		"commentsCount": 3.0, "isLocked": true, "isDraft": false, "isPullRequest": true,
		"createdAt": "2026-01-01T00:00:00Z", "updatedAt": "2026-01-03T00:00:00Z", "closedAt": "2026-01-02T00:00:00Z",
	}}
	if rows := decode[[]any](t, got.stdout); !reflect.DeepEqual(rows, want) {
		t.Errorf("got  %v\nwant %v", rows, want)
	}
	assertNoSecret(t, got)
}

func TestSearchIssuesJSONHasGHShapes(t *testing.T) {
	outsideGit(t)
	api := searchAPI(t, 1, searchedIssue)

	got := run(t, opts{api: api.Server}, "search", "issues", "broken", "--json", "state,author,labels,assignees,closedAt,isPullRequest")

	want := []any{map[string]any{
		"state": "open", "labels": []any{}, "assignees": []any{}, "closedAt": "0001-01-01T00:00:00Z", "isPullRequest": false,
		"author": map[string]any{"id": "BOT_1", "is_bot": false, "login": "dependabot[bot]", "type": "Bot", "url": "https://github.com/apps/dependabot"},
	}}
	if rows := decode[[]any](t, got.stdout); !reflect.DeepEqual(rows, want) {
		t.Errorf("got  %v\nwant %v", rows, want)
	}
}

func TestSearchTables(t *testing.T) {
	tests := map[string]struct {
		args  []string
		items []string
		want  []string
	}{
		"prs": {[]string{"prs", "x"}, []string{searchedPR}, []string{
			`REPOSITORY\s+NUMBER\s+STATE\s+TITLE\s+LABELS\s+UPDATEDAT$`, `o/r\s+7\s+merged\s+Fix it\s+bug\s+2026-01-03T00:00:00Z$`}},
		"issues and pull requests": {[]string{"issues", "x", "--include-prs"}, []string{searchedPR, searchedIssue}, []string{
			`KIND\s+REPOSITORY\s`, `pr\s+o/r\s+7\s`, `issue\s+o/r\s+8\s+open\s+Broken\s`}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			outsideGit(t)
			api := searchAPI(t, len(tt.items), tt.items...)

			got := run(t, opts{api: api.Server}, append([]string{"search"}, tt.args...)...)

			for _, line := range tt.want {
				if !matches(line, got.stdout) {
					t.Errorf("stdout lacks %q:\n%s", line, got.stdout)
				}
			}
		})
	}
}

func TestSearchWebOpensTheSearchPage(t *testing.T) {
	tests := map[string]struct {
		args []string
		want url.Values
	}{
		"prs": {[]string{"prs", "two words", "-R", "a/b", "-R", "c/d", "--sort", "updated"},
			url.Values{"type": {"issues"}, "q": {`"two words" repo:a/b repo:c/d type:pr`}, "sort": {"updated"}}},
		// github.com/search has path: instead of filename: and extension:.
		"code": {[]string{"code", "lint", "--filename", "package", "--extension", "json"},
			url.Values{"type": {"code"}, "q": {"lint path:package.json"}}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			outsideGit(t)
			var opened string
			api := searchAPI(t, 0)

			got := run(t, opts{api: api.Server, browse: func(u string) error { opened = u; return nil }},
				append([]string{"search"}, append(tt.args, "--web")...)...)

			u, err := url.Parse(opened)
			if got.code != output.OK || err != nil || u.Host != "github.com" || u.Path != "/search" || !reflect.DeepEqual(u.Query(), tt.want) {
				t.Errorf("got %d %q, opened %q, want %v", got.code, got.stderr, opened, tt.want)
			}
			if len(api.Calls()) != 0 {
				t.Errorf("%d requests", len(api.Calls()))
			}
		})
	}
}

func TestSearchUsesTheAccountOfTheRepositoryItRunsIn(t *testing.T) {
	helper := "#!/bin/sh\n[ \"$1\" = get ] || exit 0\nuser=default\nwhile IFS== read -r k v; do [ \"$k\" = username ] && user=$v; done\n" +
		"printf 'username=%s\\npassword=token-of-%s\\n' \"$user\" \"$user\"\n"
	gitRepo(t, helper, []string{"remote", "add", "origin", "https://alice@github.com/o/r.git"})
	api := searchAPI(t, 0)

	run(t, opts{api: api.Server}, "search", "prs", "x", "-R", "other/repo")
	t.Chdir(t.TempDir())
	run(t, opts{api: api.Server}, "search", "prs", "x")

	var tokens []string
	for _, c := range api.Calls() {
		tokens = append(tokens, strings.TrimPrefix(c.Header.Get("Authorization"), "Bearer "))
	}
	if want := []string{"token-of-alice", "token-of-default"}; !slices.Equal(tokens, want) {
		t.Errorf("tokens = %v, want %v", tokens, want)
	}
}
