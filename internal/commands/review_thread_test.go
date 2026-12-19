package commands_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const (
	discussion = "https://github.com/o/r/pull/7#discussion_r"
	replyURL   = discussion + "99"
)

// threadNode is review thread id of pull request 7 in repository, whose
// comments, oldest first, have the REST ids comments.
func threadNode(repository, id string, resolved bool, comments ...string) string {
	owner, name, _ := strings.Cut(repository, "/")
	var nodes, ids []string
	for _, c := range comments {
		nodes = append(nodes, `{"author":{"login":"rev"},"body":"Comment `+c+`","createdAt":"2026-01-01T00:00:00Z","url":"`+discussion+c+`"}`)
		ids = append(ids, `{"fullDatabaseId":"`+c+`"}`)
	}
	return fmt.Sprintf(`{"__typename":"PullRequestReviewThread","id":%q,"path":"main.go","line":12,"isOutdated":false,"isResolved":%t,`+
		`"comments":{"nodes":[%s]},"commentIds":{"nodes":[%s]},"pullRequest":{"number":7,"repository":{"name":%q,"owner":{"login":%q}}}}`,
		id, resolved, strings.Join(nodes, ","), strings.Join(ids, ","), name, owner)
}

// threadWorld answers for the review threads T1, with comments 11 and 12, and
// T2, with comment 21. node is what looking up any id finds. Replies and
// resolving succeed.
func threadWorld(node string) map[string]route {
	threads := []string{threadNode("o/r", "T1", false, "11", "12"), threadNode("o/r", "T2", false, "21")}
	return map[string]route{
		"POST /repos/{owner}/{repo}/pulls/{n}/comments/{id}/replies": reply(201, `{"id":99,"node_id":"PRRC_99","html_url":"`+replyURL+
			`","body":"Done","user":{"login":"me"},"created_at":"2026-01-02T00:00:00Z"}`),
		"POST /graphql": func(c restCall) (int, string) {
			switch {
			case isMutation(c):
				return 200, data(`{"resolveReviewThread":{"thread":` + threadNode("o/r", "T1", true, "11", "12") + `}}`)
			case strings.Contains(c.Body, "node(id:"):
				return 200, data(`{"node":` + node + `}`)
			default:
				return 200, data(`{"repository":{"pullRequest":{"reviewThreads":{"nodes":[` + strings.Join(threads, ",") + `]}}}}`)
			}
		},
	}
}

var openThread = threadNode("o/r", "T1", false, "11", "12")

func isMutation(c restCall) bool {
	return c.Path == "/graphql" && strings.Contains(c.Body, `"mutation(`)
}

// mutations are the variables of the GraphQL mutations sent.
func mutations(t *testing.T, f *fakeREST) []map[string]any {
	t.Helper()
	var sent []map[string]any
	for _, c := range f.Calls() {
		if isMutation(c) {
			call := decode[gqlCall](t, c.Body)
			if !strings.Contains(call.Query, "resolveReviewThread(") {
				t.Errorf("unexpected mutation %s", call.Query)
			}
			sent = append(sent, call.Variables)
		}
	}
	return sent
}

func TestReviewCommentsOutputNamesTheThreadForReplyAndResolve(t *testing.T) {
	githubRepo(t)
	listed := run(t, opts{api: restAPI(t, threadWorld(openThread)).Server}, "review", "comments", "7", "--json")
	thread := decode[[]struct {
		ID, URL  string
		Comments []struct{ URL string }
	}](t, listed.stdout)[0]
	if len(thread.Comments) != 2 {
		t.Fatalf("listed %+v", thread)
	}

	for name, arg := range map[string]string{
		"id":                    thread.ID,
		"url":                   thread.URL,
		"url of a reply":        thread.Comments[1].URL,
		"url in the diff":       "https://github.com/o/r/pull/7/files#r12",
		"url in the changes":    "https://github.com/o/r/pull/7/changes#r11",
		"url with a wider path": "https://github.com/o/r/pull/7/changes/abc123#r12",
	} {
		t.Run(name, func(t *testing.T) {
			api := restAPI(t, threadWorld(openThread))

			replied := run(t, opts{api: api.Server}, "review", "reply", arg, "--body", "Done")
			resolved := run(t, opts{api: api.Server}, "review", "resolve", arg)

			if replied.code != output.OK || replied.stdout != replyURL+"\n" {
				t.Errorf("reply: got %d %q %q", replied.code, replied.stdout, replied.stderr)
			}
			if want := []string{`POST /repos/o/r/pulls/7/comments/11/replies {"body":"Done"}`}; !reflect.DeepEqual(api.Writes(), want) {
				t.Errorf("reply sent %q, want %q", api.Writes(), want)
			}
			if resolved.code != output.OK || resolved.stdout != discussion+"11\n" {
				t.Errorf("resolve: got %d %q %q", resolved.code, resolved.stdout, resolved.stderr)
			}
			if got, want := mutations(t, api), []map[string]any{{"id": "T1"}}; !reflect.DeepEqual(got, want) {
				t.Errorf("resolve sent %v, want %v", got, want)
			}
			assertNoSecret(t, replied)
			assertNoSecret(t, resolved)
		})
	}
}

func TestReviewReplyJSONAndAuditLog(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, threadWorld(openThread))

	got := run(t, opts{api: api.Server, stdin: "Line 1\nLine 2\n"}, "review", "reply", "T1", "--body-file", "-", "--json")

	want := map[string]any{"threadId": "T1", "url": replyURL, "author": map[string]any{"login": "me"}, "body": "Done", "createdAt": "2026-01-02T00:00:00Z"}
	if c := decode[map[string]any](t, got.stdout); got.code != output.OK || !reflect.DeepEqual(c, want) {
		t.Errorf("got %d %v, want %v", got.code, c, want)
	}
	if sent := []string{`POST /repos/o/r/pulls/7/comments/11/replies {"body":"Line 1\nLine 2\n"}`}; !reflect.DeepEqual(api.Writes(), sent) {
		t.Errorf("sent %q, want %q", api.Writes(), sent)
	}
	assertLogged(t, "o/r", map[string]any{"status": 201.0, "url": replyURL}, nil)
}

func TestReviewWritesToAnotherRepositoryNeedItNamed(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, threadWorld(threadNode("x/y", "T9", false, "31")))

	for _, args := range [][]string{{"review", "reply", "T9", "--body", "Done"}, {"review", "resolve", "T9"}} {
		got := run(t, opts{api: api.Server}, args...)
		if got.code != output.Usage || !strings.Contains(got.stderr, "-R x/y") {
			t.Errorf("%s: got %d %q", args[1], got.code, got.stderr)
		}
	}
	if sent := mutations(t, api); len(api.Writes())+len(sent) != 0 {
		t.Fatalf("sent %v %v, want nothing", api.Writes(), sent)
	}

	got := run(t, opts{api: api.Server}, "review", "reply", "T9", "--body", "Done", "-R", "X/y")

	if want := []string{`POST /repos/x/y/pulls/7/comments/31/replies {"body":"Done"}`}; got.code != output.OK || !reflect.DeepEqual(api.Writes(), want) {
		t.Errorf("got %d %q, sent %q, want %q", got.code, got.stderr, api.Writes(), want)
	}
}

func assertLogged(t *testing.T, repository string, result map[string]any, kind any) {
	t.Helper()
	log := auditLog(t)
	if len(log) != 1 {
		t.Fatalf("audit log has %d lines, want 1", len(log))
	}
	if l := log[0]; l["repo"] != repository || l["target"] != "#7" || !reflect.DeepEqual(l["result"], any(result)) || l["error"] != kind {
		t.Errorf("audit line = %v", l)
	}
}

func TestReviewResolveJSONAndAuditLog(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, threadWorld(openThread))

	got := run(t, opts{api: api.Server}, "review", "resolve", "T1", "--json")

	thread := decode[map[string]any](t, got.stdout)
	if comments, _ := thread["comments"].([]any); got.code != output.OK || thread["id"] != "T1" || thread["isResolved"] != true ||
		thread["path"] != "main.go" || thread["url"] != discussion+"11" || len(comments) != 2 {
		t.Errorf("got %d %v", got.code, thread)
	}
	assertLogged(t, "o/r", map[string]any{"status": 200.0, "url": discussion + "11"}, nil)
}

func TestReviewResolveOfAResolvedThreadSucceedsWithoutAWrite(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, threadWorld(threadNode("o/r", "T1", true, "11")))

	got := run(t, opts{api: api.Server}, "review", "resolve", "T1", "--json", "id,isResolved")
	dry := run(t, opts{api: api.Server}, "review", "resolve", "T1", "--dry-run")

	if got.code != output.OK || got.stdout != `{"id":"T1","isResolved":true}`+"\n" || !strings.Contains(got.stderr, "already resolved") {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
	if dry.code != output.OK || dry.stdout != "nothing to send\n" {
		t.Errorf("--dry-run: got %d %q %q", dry.code, dry.stdout, dry.stderr)
	}
	if sent, log := mutations(t, api), auditLog(t); len(sent) != 0 || len(log) != 0 {
		t.Errorf("sent %v and logged %v, want nothing", sent, log)
	}
}

func TestReviewWritesDryRunSendsAndLogsNothing(t *testing.T) {
	type operation struct {
		Method, Path string
		Body         map[string]any
	}
	tests := []struct {
		args []string
		path string
		body func(map[string]any) bool
	}{
		{[]string{"review", "reply", "T1", "--body", "Done"}, "/repos/o/r/pulls/7/comments/11/replies",
			func(b map[string]any) bool { return b["body"] == "Done" }},
		{[]string{"review", "resolve", "T1"}, "/graphql",
			func(b map[string]any) bool {
				query, _ := b["query"].(string)
				return strings.Contains(query, "resolveReviewThread(") && reflect.DeepEqual(b["variables"], map[string]any{"id": "T1"})
			}},
	}
	for _, tt := range tests {
		t.Run(tt.args[1], func(t *testing.T) {
			githubRepo(t)
			api := restAPI(t, threadWorld(openThread))

			got := run(t, opts{api: api.Server}, append(tt.args, "--dry-run", "--json")...)

			plan := decode[struct{ Operations []operation }](t, got.stdout).Operations
			if got.code != output.OK || len(plan) != 1 || plan[0].Method != "POST" || plan[0].Path != tt.path || !tt.body(plan[0].Body) {
				t.Errorf("got %d %+v", got.code, plan)
			}
			if writes, sent, log := api.Writes(), mutations(t, api), auditLog(t); len(writes)+len(sent)+len(log) != 0 {
				t.Errorf("sent %v %v and logged %v, want nothing", writes, sent, log)
			}
		})
	}
}

func TestReviewResolveFailureIsClassifiedAndLogged(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		code   output.ExitCode
		kind   string
	}{
		{"FORBIDDEN", 200, gqlError("FORBIDDEN"), output.Forbidden, "missing_scope"},
		{"INSUFFICIENT_SCOPES", 200, gqlError("INSUFFICIENT_SCOPES"), output.Forbidden, "missing_scope"},
		{"NOT_FOUND", 200, gqlError("NOT_FOUND"), output.NotFound, "not_found"},
		{"UNPROCESSABLE", 200, gqlError("UNPROCESSABLE"), output.Usage, "validation_failed"},
		{"RATE_LIMITED", 200, gqlError("RATE_LIMITED"), output.RateLimited, "rate_limited"},
		{"another type", 200, gqlError("SOMETHING"), output.Unexpected, "unexpected"},
		{"401", 401, `{"message":"Bad credentials"}`, output.Unauthorized, "unauthorized"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			world := threadWorld(openThread)
			read := world["POST /graphql"]
			world["POST /graphql"] = func(c restCall) (int, string) {
				if isMutation(c) {
					return tt.status, tt.body
				}
				return read(c)
			}
			api := restAPI(t, world)

			got := run(t, opts{api: api.Server}, "review", "resolve", "T1", "--json")

			if e := jsonError(t, got.stderr); got.code != tt.code || e["kind"] != tt.kind || got.stdout != "" {
				t.Errorf("got %d %v %q, want %d %s", got.code, e, got.stdout, tt.code, tt.kind)
			}
			assertLogged(t, "o/r", map[string]any{"status": float64(tt.status), "url": discussion + "11"}, tt.kind)
		})
	}
}

func TestReviewResolveIsNotSentToAnotherHost(t *testing.T) {
	githubRepo(t)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("another host got %s %s, Authorization %t", r.Method, r.URL.Path, r.Header.Get("Authorization") != "")
	}))
	defer other.Close()
	redirected := false
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, _ := io.ReadAll(r.Body); strings.Contains(string(body), `"mutation(`) {
			redirected = true
			http.Redirect(w, r, other.URL+"/graphql", http.StatusTemporaryRedirect)
			return
		}
		fmt.Fprint(w, data(`{"node":`+openThread+`}`))
	}))
	defer api.Close()

	got := run(t, opts{api: api}, "review", "resolve", "T1")

	if got.code == output.OK || !redirected {
		t.Errorf("got %d %q, redirected %t; want a failure", got.code, got.stdout, redirected)
	}
	if log := auditLog(t); len(log) != 1 {
		t.Errorf("audit log = %v, want the attempt", log)
	}
	assertNoSecret(t, got)
}

func TestReviewWritesRejectAnythingButAThread(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		name, arg, node string
		code            output.ExitCode
		kind, says      string
	}{
		{"a number", "7", openThread, output.Usage, "usage", "not a review thread"},
		{"a pull request URL", "https://github.com/o/r/pull/7", openThread, output.Usage, "usage", "not a review thread"},
		{"an issue comment URL", "https://github.com/o/r/pull/7#issuecomment-1", openThread, output.Usage, "usage", "not a review thread"},
		{"another host", "https://gitlab.com/o/r/pull/7#discussion_r11", openThread, output.Usage, "unsupported_host", "gitlab.com"},
		{"the id of something else", "PRRC_1", `{"__typename":"PullRequestReviewComment"}`, output.Usage, "usage", "PullRequestReviewComment"},
		{"a comment the pull request lacks", discussion + "404", openThread, output.NotFound, "not_found", "404"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := restAPI(t, threadWorld(tt.node))

			for _, args := range [][]string{{"review", "reply", tt.arg, "--body", "Done", "--json"}, {"review", "resolve", tt.arg, "--json"}} {
				got := run(t, opts{api: api.Server}, args...)

				e := jsonError(t, got.stderr)
				if message, _ := e["message"].(string); got.code != tt.code || e["kind"] != tt.kind || !strings.Contains(message, tt.says) {
					t.Errorf("%s: got %d %v", args[1], got.code, e)
				}
			}
			if writes, sent := api.Writes(), mutations(t, api); len(writes)+len(sent) != 0 {
				t.Errorf("sent %v %v, want nothing", writes, sent)
			}
		})
	}
}

func TestReviewReplyNeedsABody(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, threadWorld(openThread))

	for name, tt := range map[string]struct {
		args []string
		says string
	}{
		"none without a terminal": {nil, "--body"},
		"empty":                   {[]string{"--body", ""}, "empty"},
		"two":                     {[]string{"--body", "x", "--body-file", "-"}, "body-file"},
	} {
		got := run(t, opts{api: api.Server}, append([]string{"review", "reply", "T1"}, tt.args...)...)

		if got.code != output.Usage || !strings.Contains(got.stderr, tt.says) {
			t.Errorf("%s: got %d %q", name, got.code, got.stderr)
		}
	}
	if calls := api.Calls(); len(calls) != 0 {
		t.Errorf("sent %v, want nothing", calls)
	}
	typed := run(t, opts{api: api.Server, stdin: "Typed\n", interactive: true}, "review", "reply", "T1")
	if want := []string{`POST /repos/o/r/pulls/7/comments/11/replies {"body":"Typed"}`}; typed.code != output.OK || !reflect.DeepEqual(api.Writes(), want) {
		t.Errorf("typed: got %d %q, sent %q", typed.code, typed.stderr, api.Writes())
	}
}
