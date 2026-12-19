package commands_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// signature stands for what gives access in the query of a URL that GitHub
// redirects to.
const signature = "c2lnbmF0dXJl"

func assertNoSignature(t *testing.T, got result) {
	t.Helper()
	for _, s := range []string{got.stdout, got.stderr} {
		if strings.Contains(s, signature) || strings.Contains(s, "sig=") {
			t.Errorf("the query of the redirect target leaked: %s", s)
		}
	}
	if log := fmt.Sprint(auditLog(t)); strings.Contains(log, signature) || strings.Contains(log, "sig=") {
		t.Errorf("the query of the redirect target is in the local log: %s", log)
	}
}

// redirectAPI answers every request with status and a Location.
func redirectAPI(t *testing.T, status int, location string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", location)
		w.WriteHeader(status)
	}))
	t.Cleanup(s.Close)
	return s
}

func TestAPIRedirectToAnotherHostIsNotAUsageErrorAndHidesItsQuery(t *testing.T) {
	const query = "?se=2026&sig=" + signature
	for _, tt := range []struct {
		name, location string
		status         int
		kind           string
		args           []string
	}{
		{"log of a job", "https://logs.example/job-logs.txt" + query, 302, "redirect_refused", []string{"api", "repos/o/r/actions/jobs/1/logs"}},
		{"write", "https://logs.example/x" + query, 302, "redirect_refused", []string{"api", "-X", "DELETE", "repos/o/r/labels/x", "--yes"}},
		{"body that cannot be sent again", "https://logs.example/x" + query, 307, "redirect_refused", []string{"api", "repos/o/r/issues", "--input", "-", "--yes"}},
		{"unparsable URL", "https://logs.example/%zz a" + query, 302, "unexpected", []string{"api", "repos/o/r"}},
		{"unparsable path", "/%zz" + query, 302, "unexpected", []string{"api", "repos/o/r"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := redirectAPI(t, tt.status, tt.location)

			got := run(t, opts{api: api, stdin: `{}`}, tt.args...)

			if got.code != output.Unexpected {
				t.Errorf("got %d %q, want 1", got.code, got.stderr)
			}
			if tt.kind == "redirect_refused" && !strings.Contains(got.stderr, "ghm ci logs") {
				t.Errorf("stderr = %q, want a hint naming ghm ci logs", got.stderr)
			}
			assertNoSignature(t, got)
			assertNoSecret(t, got)
			if len(tt.args) > 2 {
				if log := auditLog(t); len(log) != 1 || log[0]["error"] != tt.kind {
					t.Errorf("audit log = %v, want one line with %s", log, tt.kind)
				}
			}
		})
	}
}

func TestJSONErrorHidesARedirectTargetsQuery(t *testing.T) {
	githubRepo(t)
	api := redirectAPI(t, 302, "https://logs.example/x?sig="+signature)

	got := run(t, opts{api: api}, "pr", "view", "7", "--json")

	if e := jsonError(t, got.stderr); e["code"] != 1.0 || e["kind"] != "redirect_refused" || !strings.Contains(e["message"].(string), "logs.example") {
		t.Errorf("error = %v", e)
	}
	assertNoSignature(t, got)
}

func TestPRCreateWarningHidesARedirectTargetsQuery(t *testing.T) {
	sha := featRepo(t)
	github := restAPI(t, prWorld(sha)).Config.Handler
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/labels") {
			http.Redirect(w, r, "https://logs.example/x?sig="+signature, http.StatusFound)
			return
		}
		github.ServeHTTP(w, r)
	}))
	t.Cleanup(api.Close)

	got := run(t, opts{api: api}, "pr", "create", "--title", "Fix it", "--label", "bug", "--json")

	if pr := decode[struct{ Warnings []struct{ Step string } }](t, got.stdout); got.code != output.OK || len(pr.Warnings) != 1 || pr.Warnings[0].Step != "label" {
		t.Fatalf("got %d %s %s, want a warning about the label", got.code, got.stdout, got.stderr)
	}
	assertNoSignature(t, got)
}

func TestDoctorHidesARedirectTargetsQuery(t *testing.T) {
	githubRepo(t)
	api := redirectAPI(t, 302, "https://logs.example/x?sig="+signature)

	got := run(t, opts{api: api}, "doctor")

	if !strings.Contains(got.stdout, "logs.example") {
		t.Fatalf("stdout = %q, want the failed request", got.stdout)
	}
	assertNoSignature(t, got)
}
