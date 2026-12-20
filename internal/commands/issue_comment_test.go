package commands_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const commentURL = "https://github.com/o/r/issues/7#issuecomment-1"

// commentsAPI accepts every comment, as GitHub answers for issue 7 of o/r.
func commentsAPI(t *testing.T) *fakeREST {
	return restAPI(t, map[string]route{
		"POST /repos/{owner}/{repo}/issues/{n}/comments": reply(201, `{"id":1,"node_id":"IC_1","html_url":"`+commentURL+
			`","body":"Done","user":{"login":"me"},"created_at":"2026-01-01T00:00:00Z"}`),
	})
}

func TestIssueCommentPostsTheBody(t *testing.T) {
	githubRepo(t)
	file := filepath.Join(t.TempDir(), "notes.md")
	writeFile(t, file, "From a file\n")
	posted := func(path, body string) []string {
		return []string{"POST " + path + ` {"body":` + jsonString(body) + `}`}
	}
	tests := []struct {
		name        string
		args        []string
		stdin       string
		interactive bool
		want        []string
	}{
		{"--body", []string{"7", "--body", "Done"}, "", false, posted("/repos/o/r/issues/7/comments", "Done")},
		{"--body-file", []string{"7", "--body-file", file}, "", false, posted("/repos/o/r/issues/7/comments", "From a file\n")},
		{"--body-file -", []string{"#7", "-F", "-"}, "Line 1\nLine 2\n", false, posted("/repos/o/r/issues/7/comments", "Line 1\nLine 2\n")},
		{"a line typed at the terminal", []string{"7"}, "Typed\n", true, posted("/repos/o/r/issues/7/comments", "Typed")},
		{"an issue URL", []string{"https://github.com/x/y/issues/8", "-b", "Done"}, "", false, posted("/repos/x/y/issues/8/comments", "Done")},
		{"a pull request URL", []string{"https://github.com/x/y/pull/9", "-b", "Done"}, "", false, posted("/repos/x/y/issues/9/comments", "Done")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := commentsAPI(t)

			got := run(t, opts{api: api.Server, stdin: tt.stdin, interactive: tt.interactive}, append([]string{"issue", "comment"}, tt.args...)...)

			if got.code != output.OK || got.stdout != commentURL+"\n" {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if !reflect.DeepEqual(api.Writes(), tt.want) {
				t.Errorf("writes = %q, want %q", api.Writes(), tt.want)
			}
			assertNoSecret(t, got)
		})
	}
}

func TestIssueCommentJSONAndAuditLog(t *testing.T) {
	githubRepo(t)
	api := commentsAPI(t)

	got := run(t, opts{api: api.Server}, "issue", "comment", "7", "--body", "Done", "--json")

	want := map[string]any{"id": "IC_1", "url": commentURL, "author": map[string]any{"login": "me"}, "body": "Done", "createdAt": "2026-01-01T00:00:00Z"}
	if c := decode[map[string]any](t, got.stdout); got.code != output.OK || !reflect.DeepEqual(c, want) {
		t.Errorf("got %d %v, want %v", got.code, c, want)
	}
	log := auditLog(t)
	if len(log) != 1 {
		t.Fatalf("audit log has %d lines, want 1", len(log))
	}
	if log[0]["repo"] != "o/r" || log[0]["target"] != "#7" ||
		!reflect.DeepEqual(log[0]["result"], map[string]any{"status": 201.0, "url": commentURL}) {
		t.Errorf("audit line = %v", log[0])
	}
}

func TestIssueCommentDryRunSendsAndLogsNothing(t *testing.T) {
	githubRepo(t)
	api := commentsAPI(t)

	got := run(t, opts{api: api.Server}, "issue", "comment", "7", "--body", "Done", "--dry-run", "--json")

	want := `{"operations":[{"method":"POST","path":"/repos/o/r/issues/7/comments","body":{"body":"Done"}}]}` + "\n"
	if got.code != output.OK || got.stdout != want {
		t.Errorf("got %d %q %q, want %q", got.code, got.stdout, got.stderr, want)
	}
	if calls, log := api.Calls(), auditLog(t); len(calls) != 0 || len(log) != 0 {
		t.Errorf("sent %v and logged %v, want nothing", calls, log)
	}
}

func TestIssueCommentRejectsItsCommandLineBeforeSending(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		name string
		args []string
		kind string
		says string
	}{
		{"no body without a terminal", []string{"7"}, "usage", "--body"},
		{"an empty body", []string{"7", "--body", ""}, "usage", "empty"},
		{"a blank body", []string{"7", "--body-file", "-"}, "usage", "empty"},
		{"two bodies", []string{"7", "--body", "x", "--body-file", "-"}, "usage", "body-file"},
		{"a branch", []string{"feat", "--body", "x"}, "usage", "feat"},
		{"another kind of URL", []string{"https://github.com/o/r/commit/1", "--body", "x"}, "usage", "/issues/"},
		{"another host", []string{"https://gitlab.com/o/r/pull/7", "--body", "x"}, "unsupported_host", "gitlab.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := commentsAPI(t)

			got := run(t, opts{api: api.Server, stdin: " \n"}, append([]string{"issue", "comment", "--json"}, tt.args...)...)

			e := jsonError(t, got.stderr)
			if message, _ := e["message"].(string); got.code != output.Usage || e["kind"] != tt.kind || !strings.Contains(message, tt.says) {
				t.Errorf("got %d %v", got.code, e)
			}
			if calls := api.Calls(); len(calls) != 0 {
				t.Errorf("sent %v, want nothing", calls)
			}
		})
	}
}

func TestIssueCommentFailureIsClassifiedAndLogged(t *testing.T) {
	githubRepo(t)
	for status, want := range map[int]struct {
		code output.ExitCode
		kind string
	}{
		http.StatusNotFound:            {output.NotFound, "not_found"},
		http.StatusForbidden:           {output.Forbidden, "missing_scope"},
		http.StatusUnprocessableEntity: {output.Usage, "validation_failed"},
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			api := restAPI(t, map[string]route{"POST /repos/o/r/issues/7/comments": reply(status, `{"message":"nope"}`)})

			got := run(t, opts{api: api.Server}, "issue", "comment", "7", "--body", "Done", "--json")

			if e := jsonError(t, got.stderr); got.code != want.code || e["kind"] != want.kind {
				t.Errorf("got %d %v, want %d %s", got.code, e, want.code, want.kind)
			}
			if log := auditLog(t); len(log) != 1 || log[0]["error"] != want.kind || log[0]["target"] != "#7" {
				t.Errorf("audit log = %v", log)
			}
		})
	}
}

func TestIssueCommentIsNotSentToAnotherHost(t *testing.T) {
	githubRepo(t)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("another host got %s %s, Authorization %t", r.Method, r.URL.Path, r.Header.Get("Authorization") != "")
	}))
	defer other.Close()
	api := httptest.NewServer(http.RedirectHandler(other.URL+"/elsewhere", http.StatusTemporaryRedirect))
	defer api.Close()

	got := run(t, opts{api: api}, "issue", "comment", "7", "--body", "Done", "--json")

	if got.code == output.OK {
		t.Errorf("got 0 %q, want a failure", got.stdout)
	}
	assertNoSecret(t, got)
}
