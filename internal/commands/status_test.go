package commands_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/output"
)

// fakeStatus is what GitHub knows about the user "me". Each comment is served
// at /comments/KEY, and HOST in a notification stands for the API's URL.
type fakeStatus struct {
	search        string
	notifications []string
	events        []string
	comments      map[string]string
	// fail answers a path with a status and body instead.
	fail map[string]func(w http.ResponseWriter)
}

func (f fakeStatus) serve(t *testing.T) *fakeREST {
	t.Helper()
	api := &fakeREST{}
	api.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		api.mu.Lock()
		api.calls = append(api.calls, restCall{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), string(body)})
		api.mu.Unlock()
		// GitHub caps the size of a page of notifications at 50.
		list := func(items []string, most int) {
			page, size := 1, most
			if n, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil {
				page = n
			}
			if n, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil {
				size = min(n, most)
			}
			start, end := min((page-1)*size, len(items)), min(page*size, len(items))
			if end < len(items) {
				w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=%d>; rel="next"`, r.Host, r.URL.Path, page+1))
			}
			fmt.Fprint(w, "["+strings.ReplaceAll(strings.Join(items[start:end], ","), "HOST", "http://"+r.Host)+"]")
		}
		comment, found := f.comments[strings.TrimPrefix(r.URL.Path, "/comments/")]
		switch {
		case f.fail[r.URL.Path] != nil:
			f.fail[r.URL.Path](w)
		case r.URL.Path == "/user":
			fmt.Fprint(w, `{"login":"me"}`)
		case r.URL.Path == "/graphql" && f.search == "":
			fmt.Fprint(w, data(`{"assigned":{"nodes":[]},"reviews":{"nodes":[]}}`))
		case r.URL.Path == "/graphql":
			fmt.Fprint(w, f.search)
		case r.URL.Path == "/notifications":
			list(f.notifications, 50)
		case r.URL.Path == "/users/me/received_events":
			list(f.events, 100)
		case found:
			fmt.Fprint(w, comment)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		}
	}))
	t.Cleanup(api.Close)
	return api
}

func failWith(status int, header, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		if k, v, ok := strings.Cut(header, ": "); ok {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}
}

func statusNode(typeName, repo string, n int) string {
	_, name, _ := strings.Cut(repo, "/")
	return fmt.Sprintf(`{"__typename":%q,"number":%d,"title":"T%d","url":"https://github.com/%s/x/%d","updatedAt":"2026-01-01T00:00:00Z",`+
		`"repository":{"name":%q,"nameWithOwner":%q}}`, typeName, n, n, repo, n, name, repo)
}

func notification(reason, repo string, n int, comment string) string {
	return fmt.Sprintf(`{"reason":%q,"updated_at":"2026-01-02T00:00:00Z","repository":{"full_name":%q},`+
		`"subject":{"title":"T%d","type":"Issue","url":"HOST/repos/%s/issues/%d","latest_comment_url":"HOST/comments/%s"}}`, reason, repo, n, repo, n, comment)
}

func commentBody(body string) string {
	b, _ := json.Marshal(map[string]string{"body": body, "html_url": "https://github.com/c"})
	return string(b)
}

func event(eventType, repo, payload string) string {
	return fmt.Sprintf(`{"type":%q,"repo":{"name":%q},"created_at":"2026-01-03T00:00:00Z","payload":%s}`, eventType, repo, payload)
}

func issueOpened(repo string, n int) string {
	return event("IssuesEvent", repo, fmt.Sprintf(`{"action":"opened","issue":{"number":%d,"title":"T%d","html_url":"https://github.com/i/%d"}}`, n, n, n))
}

// refs lists the items of a section of status --json as owner/repo#number.
func refs(t *testing.T, stdout, section string) []string {
	t.Helper()
	out := []string{}
	var report map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("%v: %q", err, stdout)
	}
	for _, i := range decode[[]struct {
		Number     int
		Repository struct{ NameWithOwner string }
	}](t, string(report[section])) {
		out = append(out, fmt.Sprintf("%s#%d", i.Repository.NameWithOwner, i.Number))
	}
	return out
}

func statusOutsideGit(t *testing.T) { authtest.Git(t, authtest.Helper(secret)) }

func TestStatusJSONHasEverySection(t *testing.T) {
	statusOutsideGit(t)
	api := fakeStatus{
		search: data(`{"assigned":{"issueCount":2,"nodes":[` + statusNode("Issue", "o/r", 1) + `,` + statusNode("PullRequest", "o/r", 2) +
			`]},"reviews":{"issueCount":1,"nodes":[` + statusNode("PullRequest", "x/y", 3) + `]}}`),
		notifications: []string{notification("mention", "o/r", 4, "a")},
		comments:      map[string]string{"a": commentBody("ping @me\nplease")},
		events: []string{
			issueOpened("o/r", 5),
			event("PullRequestEvent", "o/r", `{"action":"opened","pull_request":{"number":6,"url":"https://api.github.com/repos/o/r/pulls/6"}}`),
			event("IssueCommentEvent", "o/r", `{"action":"created","issue":{"number":7,"title":"T7","html_url":"u"},"comment":{"body":"hi","html_url":"https://github.com/c7"}}`),
			event("PullRequestReviewCommentEvent", "o/r", `{"action":"created","pull_request":{"number":8},"comment":{"body":"nit","html_url":"https://github.com/c8"}}`),
			event("IssuesEvent", "o/r", `{"action":"closed","issue":{"number":9}}`),
			event("PushEvent", "o/r", `{"size":1}`),
		},
	}.serve(t)

	got := run(t, opts{api: api.Server}, "status", "--json")

	item := func(repo string, n int, url, at string, extra map[string]any) map[string]any {
		_, name, _ := strings.Cut(repo, "/")
		m := map[string]any{"repository": map[string]any{"name": name, "nameWithOwner": repo}, "number": float64(n),
			"title": fmt.Sprintf("T%d", n), "url": url, "updatedAt": at}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	const searched, notified, happened = "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z", "2026-01-03T00:00:00Z"
	want := map[string]any{
		"assignedIssues":       []any{item("o/r", 1, "https://github.com/o/r/x/1", searched, nil)},
		"assignedPullRequests": []any{item("o/r", 2, "https://github.com/o/r/x/2", searched, nil)},
		"reviewRequests":       []any{item("x/y", 3, "https://github.com/x/y/x/3", searched, nil)},
		"mentions":             []any{item("o/r", 4, "https://github.com/c", notified, map[string]any{"body": "ping @me\nplease"})},
		"repositoryActivity": []any{
			item("o/r", 5, "https://github.com/i/5", happened, map[string]any{"event": "new issue"}),
			item("o/r", 6, "https://github.com/o/r/pull/6", happened, map[string]any{"event": "new PR", "title": ""}),
			item("o/r", 7, "https://github.com/c7", happened, map[string]any{"event": "comment", "body": "hi"}),
			item("o/r", 8, "https://github.com/c8", happened, map[string]any{"event": "comment", "body": "nit", "title": ""}),
		},
		"warnings": []any{},
	}
	if report := decode[map[string]any](t, got.stdout); got.code != output.OK || got.stderr != "" || !reflect.DeepEqual(report, want) {
		t.Errorf("got %d %q\n%v\nwant\n%v", got.code, got.stderr, report, want)
	}
	assertNoSecret(t, got)
}

func TestStatusPrintsTheFirstItemsOfEachSection(t *testing.T) {
	statusOutsideGit(t)
	var events []string
	for n := 1; n <= 12; n++ {
		events = append(events, issueOpened("o/r", n))
	}
	api := fakeStatus{events: events}.serve(t)

	got := run(t, opts{api: api.Server}, "status")

	for _, want := range []string{
		"Assigned Issues\nNothing here\n\nAssigned Pull Requests\nNothing here\n\nReview Requests\nNothing here\n\nMentions\nNothing here\n\nRepository Activity\nREPOSITORY ",
		"\nand 2 more, which --json shows\n",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
	if !matches(`o/r\s+10\s+new issue\s+T10`, got.stdout) || matches(`o/r\s+11\s`, got.stdout) {
		t.Errorf("want the first 10 events:\n%s", got.stdout)
	}
}

func TestStatusOrgAndExcludeNarrowEverySection(t *testing.T) {
	statusOutsideGit(t)
	all := func(make func(repo string, n int) string) []string {
		return []string{make("My-Org/a", 1), make("my-org/Noisy", 2), make("other/a", 3)}
	}
	api := fakeStatus{
		notifications: all(func(repo string, n int) string { return notification("mention", repo, n, "a") }),
		comments:      map[string]string{"a": commentBody("@me")},
		events:        all(issueOpened),
	}.serve(t)

	got := run(t, opts{api: api.Server}, "status", "--org", "my-org", "--exclude", "my-org/noisy,github.com/o/r", "--json")

	for _, section := range []string{"mentions", "repositoryActivity"} {
		if items := refs(t, got.stdout, section); !slices.Equal(items, []string{"My-Org/a#1"}) {
			t.Errorf("%s = %v", section, items)
		}
	}
	call, _ := api.Find(http.MethodPost, "/graphql")
	vars := decode[gqlCall](t, call.Body).Variables
	for name, qualifier := range map[string]string{"assigned": "assignee:@me", "reviews": "review-requested:@me"} {
		if want := qualifier + " state:open archived:false sort:updated-desc org:my-org -repo:my-org/noisy -repo:o/r"; vars[name] != want {
			t.Errorf("%s = %q, want %q", name, vars[name], want)
		}
	}
}

func TestStatusOrgCannotAddAQualifier(t *testing.T) {
	statusOutsideGit(t)
	api := fakeStatus{}.serve(t)

	run(t, opts{api: api.Server}, "status", "--org", "o is:closed")

	call, _ := api.Find(http.MethodPost, "/graphql")
	if q, _ := decode[gqlCall](t, call.Body).Variables["assigned"].(string); !strings.HasSuffix(q, ` org:"o is:closed"`) {
		t.Errorf("query = %q", q)
	}
}

func TestStatusListsOnlyCommentsThatMentionTheUser(t *testing.T) {
	statusOutsideGit(t)
	api := fakeStatus{
		notifications: []string{
			notification("mention", "o/r", 1, "yes"),
			notification("mention", "o/r", 2, "later-comment"),
			notification("mention", "o/r", 3, "longer-login"),
			notification("mention", "o/r", 4, "deleted"),
			notification("author", "o/r", 5, "yes"),
			notification("mention", "o/r", 6, "other-case"),
			`{"reason":"mention","repository":{"full_name":"o/r"},"subject":{"title":"a discussion","type":"Discussion","url":null,"latest_comment_url":null}}`,
		},
		comments: map[string]string{
			"yes": commentBody("cc @me"), "later-comment": commentBody("thanks"), "longer-login": commentBody("@me-too and @mel"), "other-case": commentBody("@Me, look"),
		},
	}.serve(t)

	got := run(t, opts{api: api.Server}, "status", "--json")

	if items := refs(t, got.stdout, "mentions"); got.code != output.OK || !slices.Equal(items, []string{"o/r#1", "o/r#6"}) {
		t.Errorf("got %d %q, mentions = %v", got.code, got.stderr, items)
	}
}

func TestStatusReadsEveryPageOfNotifications(t *testing.T) {
	statusOutsideGit(t)
	var notifications []string
	for n := 1; n <= 60; n++ {
		notifications = append(notifications, notification("subscribed", "o/r", n, "a"))
	}
	notifications = append(notifications, notification("mention", "o/r", 61, "a"))
	api := fakeStatus{notifications: notifications, comments: map[string]string{"a": commentBody("@me")}}.serve(t)

	got := run(t, opts{api: api.Server}, "status", "--json")

	if items := refs(t, got.stdout, "mentions"); !slices.Equal(items, []string{"o/r#61"}) {
		t.Errorf("mentions = %v %s", items, got.stderr)
	}
}

func TestStatusWithoutAccessToNotificationsSaysWhatTheyNeed(t *testing.T) {
	statusOutsideGit(t)
	api := fakeStatus{fail: map[string]func(http.ResponseWriter){
		"/notifications": failWith(http.StatusForbidden, "X-Accepted-OAuth-Scopes: notifications, repo", `{"message":"Resource not accessible by personal access token"}`),
	}}.serve(t)

	got := run(t, opts{api: api.Server}, "status", "--json")

	e := jsonError(t, got.stderr)
	if got.code != output.Forbidden || e["kind"] != "missing_scope" || e["accepted_scopes"] != "notifications, repo" || got.stdout != "" {
		t.Errorf("got %d %v, stdout %q", got.code, e, got.stdout)
	}
	if hint, _ := e["hint"].(string); !strings.Contains(hint, "notifications or repo scope") || !strings.Contains(hint, "fine-grained") {
		t.Errorf("hint = %q", hint)
	}
	assertNoSecret(t, got)
}

func TestStatusShowsTheRestWhenAnOrganizationIsClosedToIt(t *testing.T) {
	statusOutsideGit(t)
	const sso = "X-GitHub-SSO: required; url=https://github.com/orgs/acme/sso?authorization_request=1"
	denied := failWith(http.StatusForbidden, sso, `{"message":"Resource protected by organization SAML enforcement."}`)
	api := fakeStatus{
		search: `{"data":{"assigned":{"issueCount":2,"nodes":[null,` + statusNode("Issue", "o/r", 1) + `]},"reviews":{"issueCount":0,"nodes":[null]}},` +
			`"errors":[{"type":"FORBIDDEN","message":"acme needs SAML"},{"type":"FORBIDDEN","message":"acme needs SAML"}]}`,
		notifications: []string{notification("mention", "acme/a", 2, "x"), notification("mention", "acme/b", 3, "y"), notification("mention", "o/r", 4, "a")},
		comments:      map[string]string{"a": commentBody("@me")},
		fail:          map[string]func(http.ResponseWriter){"/comments/x": denied, "/comments/y": denied},
	}.serve(t)

	got := run(t, opts{api: api.Server}, "status", "--json")

	if got.code != output.OK || !slices.Equal(refs(t, got.stdout, "assignedIssues"), []string{"o/r#1"}) || !slices.Equal(refs(t, got.stdout, "mentions"), []string{"o/r#4"}) {
		t.Fatalf("got %d\n%s\n%s", got.code, got.stdout, got.stderr)
	}
	report := decode[struct {
		Warnings []struct{ Step, Error string }
	}](t, got.stdout)
	if len(report.Warnings) != 2 || report.Warnings[0].Error != "acme needs SAML" || report.Warnings[1].Step != "mentions" ||
		!strings.Contains(report.Warnings[1].Error, "https://github.com/orgs/acme/sso") {
		t.Errorf("warnings = %+v", report.Warnings)
	}
	if strings.Count(got.stderr, "warning: ") != 2 {
		t.Errorf("stderr = %q", got.stderr)
	}
}

func TestStatusWarnsWhenMoreIsAssignedThanItLists(t *testing.T) {
	statusOutsideGit(t)
	api := fakeStatus{search: data(`{"assigned":{"issueCount":140,"nodes":[` + statusNode("Issue", "o/r", 1) + `]},"reviews":{"issueCount":100,"nodes":[]}}`)}.serve(t)

	got := run(t, opts{api: api.Server}, "status")

	if got.code != output.OK || strings.Count(got.stderr, "warning: ") != 1 || !strings.Contains(got.stderr, "100 updated last of 140") {
		t.Errorf("got %d, stderr %q", got.code, got.stderr)
	}
}

func TestStatusFailsWhenASectionFails(t *testing.T) {
	boom := failWith(http.StatusUnauthorized, "", `{"message":"Bad credentials"}`)
	for name, tt := range map[string]struct {
		api  fakeStatus
		code output.ExitCode
	}{
		"search":        {fakeStatus{search: gqlError("INSUFFICIENT_SCOPES")}, output.Forbidden},
		"notifications": {fakeStatus{fail: map[string]func(http.ResponseWriter){"/notifications": boom}}, output.Unauthorized},
		"events":        {fakeStatus{fail: map[string]func(http.ResponseWriter){"/users/me/received_events": boom}}, output.Unauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			statusOutsideGit(t)
			api := tt.api.serve(t)

			got := run(t, opts{api: api.Server}, "status", "--json")

			if jsonError(t, got.stderr); got.code != tt.code || got.stdout != "" {
				t.Errorf("got %d %q %q, want %d", got.code, got.stdout, got.stderr, tt.code)
			}
		})
	}
}

func TestStatusRejectsBadFlagsWithoutARequest(t *testing.T) {
	for name, args := range map[string][]string{
		"repo":     {"-R", "o/r"},
		"exclude":  {"--exclude", "r"},
		"argument": {"o/r"},
	} {
		t.Run(name, func(t *testing.T) {
			statusOutsideGit(t)
			api := fakeStatus{}.serve(t)

			got := run(t, opts{api: api.Server}, append([]string{"status"}, args...)...)

			if got.code != output.Usage || got.stderr == "" || len(api.Calls()) != 0 {
				t.Errorf("got %d with %d calls, stderr %q", got.code, len(api.Calls()), got.stderr)
			}
		})
	}
}
