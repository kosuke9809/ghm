package commands_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const prDiff = "diff --git a/a.txt b/a.txt\nindex 1..2 100644\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n same\r\n-old\n+new\t\x1b]0;owned\x07\u009b2J\n"

func diffAPI(t *testing.T, status int, body string) *fakeREST {
	return restAPI(t, map[string]route{"GET /repos/o/r/pulls/7": reply(status, body)})
}

func TestPRDiffPrintsWhatGitHubSends(t *testing.T) {
	for name, tt := range map[string]struct {
		args   []string
		accept string
	}{
		"diff":                {[]string{"7"}, "diff"},
		"patch":               {[]string{"7", "--patch"}, "patch"},
		"never color":         {[]string{"7", "--color", "never"}, "diff"},
		"pull request by URL": {[]string{"https://github.com/o/r/pull/7"}, "diff"},
	} {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			api := diffAPI(t, http.StatusOK, prDiff)

			got := run(t, opts{api: api.Server}, append([]string{"pr", "diff"}, tt.args...)...)

			if got.code != output.OK || got.stdout != prDiff || got.stderr != "" {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if call, _ := api.Find(http.MethodGet, "/repos/o/r/pulls/7"); !strings.HasSuffix(call.Header.Get("Accept"), tt.accept) {
				t.Errorf("Accept = %q, want %s", call.Header.Get("Accept"), tt.accept)
			}
		})
	}
}

func TestPRDiffForATerminal(t *testing.T) {
	const visible = "new\t^[]0;owned^G^[[2J"
	colored := "\x1b[1;37mdiff --git a/a.txt b/a.txt\x1b[m\n\x1b[1;37mindex 1..2 100644\x1b[m\n\x1b[1;37m--- a/a.txt\x1b[m\n\x1b[1;37m+++ b/a.txt\x1b[m\n" +
		"@@ -1,2 +1,2 @@\n same\r\n\x1b[31m-old\x1b[m\n\x1b[32m+" + visible + "\x1b[m\n"
	plain := "diff --git a/a.txt b/a.txt\nindex 1..2 100644\n--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n same\r\n-old\n+" + visible + "\n"
	tests := []struct {
		name     string
		terminal bool
		noColor  string
		args     []string
		want     string
	}{
		{"auto at a terminal", true, "", nil, colored},
		{"always without a terminal", false, "1", []string{"--color", "always"}, colored},
		{"never at a terminal", true, "", []string{"--color=never"}, plain},
		{"NO_COLOR at a terminal", true, "1", nil, plain},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			t.Setenv("NO_COLOR", tt.noColor)
			api := diffAPI(t, http.StatusOK, prDiff)

			got := run(t, opts{api: api.Server, terminal: tt.terminal}, append([]string{"pr", "diff", "7"}, tt.args...)...)

			if got.code != output.OK || got.stdout != tt.want {
				t.Errorf("got %d\n%q\nwant\n%q", got.code, got.stdout, tt.want)
			}
		})
	}
}

func TestPRDiffErrors(t *testing.T) {
	const tooLarge = `{"message":"Sorry, the diff exceeded the maximum number of lines (20000)",` +
		`"errors":[{"resource":"PullRequest","field":"diff","code":"too_large"}],"status":"406"}`
	tests := []struct {
		name   string
		args   []string
		status int
		body   string
		code   output.ExitCode
		stderr []string
	}{
		{"too large", []string{"7"}, http.StatusNotAcceptable, tooLarge, output.Unexpected,
			[]string{"maximum number of lines (20000)", "`ghm pr diff 7 -R o/r --name-only`", "`ghm api repos/o/r/pulls/7/files --paginate`"}},
		{"missing pull request", []string{"7"}, http.StatusNotFound, `{"message":"Not Found"}`, output.NotFound, []string{"hint: "}},
		{"unknown color", []string{"7", "--color", "sometimes"}, http.StatusOK, prDiff, output.Usage, []string{"sometimes", "always, never, auto"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := diffAPI(t, tt.status, tt.body)

			got := run(t, opts{api: api.Server}, append([]string{"pr", "diff"}, tt.args...)...)

			if got.code != tt.code || got.stdout != "" {
				t.Errorf("got %d %q, want %d and no stdout", got.code, got.stdout, tt.code)
			}
			for _, want := range tt.stderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("stderr lacks %q:\n%s", want, got.stderr)
				}
			}
			assertNoSecret(t, got)
		})
	}
}

func TestPRDiffNameOnlyListsEveryFile(t *testing.T) {
	githubRepo(t)
	pages := map[string]string{
		"":  `[{"filename":"a b/c.txt"},{"filename":"日本語.md"}]`,
		"2": `[{"filename":"new.go","previous_filename":"old.go","status":"renamed"},{"filename":"x\u001b[2Jy\nz"}]`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7/files" {
			t.Errorf("unexpected request %s", r.URL)
		}
		if r.URL.Query().Get("page") == "" {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=2>; rel="next"`, r.Host, r.URL.Path))
		}
		fmt.Fprint(w, pages[r.URL.Query().Get("page")])
	}))
	t.Cleanup(srv.Close)

	got := run(t, opts{api: srv}, "pr", "diff", "7", "--name-only")

	if want := "a b/c.txt\n日本語.md\nnew.go\n\"x\\x1b[2Jy\\nz\"\n"; got.code != output.OK || got.stdout != want || got.stderr != "" {
		t.Errorf("got %d %q %q, want %q", got.code, got.stdout, got.stderr, want)
	}
}

func TestPRDiffNameOnlyWarnsWhenTheListMayBeCut(t *testing.T) {
	githubRepo(t)
	files := "[" + strings.Repeat(`{"filename":"f"},`, 2999) + `{"filename":"f"}]`
	api := restAPI(t, map[string]route{"GET /repos/o/r/pulls/7/files": reply(http.StatusOK, files)})

	got := run(t, opts{api: api.Server}, "pr", "diff", "7", "--name-only")

	if got.code != output.OK || strings.Count(got.stdout, "f\n") != 3000 || !strings.Contains(got.stderr, "at most 3000 files") {
		t.Errorf("got %d, %d names, stderr %q", got.code, strings.Count(got.stdout, "f\n"), got.stderr)
	}
}
