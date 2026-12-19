package commands_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/output"
)

const secret = "ghm-test-secret-7f3a9c"

// gitRepo makes a git repository with an isolated git configuration whose only
// credential helper is helper, runs git with each of cmds in it, and changes
// into it. It returns the path of the global git config file.
func gitRepo(t *testing.T, helper string, cmds ...[]string) (globalConfig string) {
	t.Helper()
	authtest.Git(t, helper)
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	for _, args := range append([][]string{{"init", "-q"}}, cmds...) {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return os.Getenv("GIT_CONFIG_GLOBAL")
}

// fakeGitHub serves /rate_limit and GET /repos/{owner}/{repo} for the repos
// listed, answering 404 for any other repository.
func fakeGitHub(t *testing.T, repos ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /rate_limit", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"resources":{"core":{"limit":5000,"remaining":4999,"reset":1700000000}}}`)
	})
	mux.HandleFunc("GET /repos/{owner}/{repo}", func(w http.ResponseWriter, r *http.Request) {
		for _, full := range repos {
			if strings.EqualFold(full, r.PathValue("owner")+"/"+r.PathValue("repo")) {
				fmt.Fprintf(w, `{"full_name":%q}`, full)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"Not Found"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

type checkRow struct {
	Check  string
	OK     bool
	Detail string
}

func checkRows(t *testing.T, stdout string) []checkRow {
	t.Helper()
	var rows []checkRow
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatalf("%v: %q", err, stdout)
	}
	return rows
}

func matches(pattern, s string) bool {
	return regexp.MustCompile(`(?m)^` + pattern).MatchString(s)
}

func assertNoSecret(t *testing.T, got result) {
	t.Helper()
	if strings.Contains(got.stdout+got.stderr, secret) {
		t.Errorf("secret leaked:\nstdout: %s\nstderr: %s", got.stdout, got.stderr)
	}
}

func TestDoctorPassesWhenEverythingWorks(t *testing.T) {
	gitRepo(t, authtest.Helper(secret), []string{"remote", "add", "origin", "https://github.com/o/r.git"})

	got := run(t, opts{api: fakeGitHub(t)}, "doctor")

	if got.code != output.OK || got.stderr != "" {
		t.Fatalf("got %d, stderr %q", got.code, got.stderr)
	}
	for _, line := range []string{
		`base repository\s+true\s+o/r`,
		`credential\s+true`,
		`api\s+true\s+reachable, 4999 of 5000 requests left, resets at 2023-11-14T22:13:20Z`,
	} {
		if !matches(line, got.stdout) {
			t.Errorf("stdout lacks %q:\n%s", line, got.stdout)
		}
	}
	assertNoSecret(t, got)
}

func TestDoctorJSONListsEveryCheck(t *testing.T) {
	gitRepo(t, authtest.Helper(secret), []string{"remote", "add", "origin", "https://github.com/o/r.git"})

	got := run(t, opts{api: fakeGitHub(t)}, "doctor", "--json")

	var names []string
	for _, row := range checkRows(t, got.stdout) {
		names = append(names, row.Check)
		if !row.OK {
			t.Errorf("%s failed: %s", row.Check, row.Detail)
		}
	}
	if want := []string{"git", "base repository", "credential helpers", "credential", "api"}; !reflect.DeepEqual(names, want) {
		t.Errorf("checks = %v, want %v", names, want)
	}
}

func TestDoctorJSONSelectsFields(t *testing.T) {
	gitRepo(t, authtest.Helper(secret), []string{"remote", "add", "origin", "https://github.com/o/r.git"})

	got := run(t, opts{api: fakeGitHub(t)}, "doctor", "--json", "ok,check", "--jq", ".[0]")

	if want := `{"check":"git","ok":true}` + "\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
}

func TestDoctorRejectsUnknownFieldAsJSON(t *testing.T) {
	gitRepo(t, authtest.Helper(secret))

	got := run(t, opts{api: fakeGitHub(t)}, "doctor", "--json", "bogus")

	e := jsonError(t, got.stderr)
	if got.code != output.Usage || got.stdout != "" {
		t.Errorf("got %d, stdout %q", got.code, got.stdout)
	}
	if want := []any{"check", "ok", "detail"}; !reflect.DeepEqual(e["available_fields"], want) {
		t.Errorf("available_fields = %v, want %v", e["available_fields"], want)
	}
}

func TestDoctorWithoutCredentialExits3WithoutTheSecret(t *testing.T) {
	noUsername := "#!/bin/sh\ncat >/dev/null\n[ \"$1\" = get ] && echo password=" + secret + "\n"
	gitRepo(t, noUsername, []string{"remote", "add", "origin", "https://github.com/o/r.git"})
	api := fakeGitHub(t)

	human := run(t, opts{api: api}, "doctor")
	asJSON := run(t, opts{api: api}, "doctor", "--json")

	if human.code != output.Unauthorized || !matches(`credential\s+false\s+no credential from git`, human.stdout) {
		t.Errorf("got %d:\n%s", human.code, human.stdout)
	}
	if !strings.Contains(human.stderr, "git fetch") {
		t.Errorf("stderr = %q, want the login hint", human.stderr)
	}
	if e := jsonError(t, asJSON.stderr); asJSON.code != output.Unauthorized || e["kind"] != "no_credential" {
		t.Errorf("got %d %v", asJSON.code, e)
	}
	rows := checkRows(t, asJSON.stdout)
	if last := rows[len(rows)-1]; last.Check != "api" || last.OK {
		t.Errorf("api check = %+v, want skipped", last)
	}
	assertNoSecret(t, human)
	assertNoSecret(t, asJSON)
}

func TestDoctorRejectedCredentialExits3(t *testing.T) {
	gitRepo(t, authtest.Helper(secret), []string{"remote", "add", "origin", "https://github.com/o/r.git"})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"Bad credentials"}`)
	}))
	t.Cleanup(api.Close)

	got := run(t, opts{api: api}, "doctor", "--json")

	if e := jsonError(t, got.stderr); got.code != output.Unauthorized || e["kind"] != "unauthorized" {
		t.Errorf("got %d %v", got.code, e)
	}
	assertNoSecret(t, got)
}

func TestDoctorListsTheHelpersGitRunsForGitHub(t *testing.T) {
	t.Setenv("GCM_CREDENTIAL_STORE", "")
	config := gitRepo(t, authtest.Helper(secret))
	helper := filepath.Join(filepath.Dir(config), "helper.sh")
	tests := []struct {
		name, config, want string
	}{
		{"none", "", "none configured for https://github.com"},
		{"matching rules", `[credential]
	helper = cache
[credential "https://github.com"]
	helper =
	helper = store
[credential "https://Alice@GitHub.com/"]
	helper = cache --timeout=1
[credential "https://*.com"]
	helper = cache --timeout=2
[credential "github.com"]
	helper = ` + helper + `
[credential "https://github.com/org"]
	helper = cache --timeout=4
[credential "https://gitlab.com"]
	helper = cache --timeout=5
`, "store, cache --timeout=2, " + helper + "; warning: store keeps the credential unencrypted in a plain text file"},
		{"gcm plaintext", `[credential]
	helper = manager
	credentialStore = plaintext
`, "manager; warning: Git Credential Manager keeps the credential unencrypted (credentialStore=plaintext)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(config, []byte(tt.config), 0o644); err != nil {
				t.Fatal(err)
			}

			got := run(t, opts{api: fakeGitHub(t)}, "doctor", "-R", "o/r", "--json", "--jq", `.[] | select(.check == "credential helpers") | .detail`)

			if got.stdout != tt.want+"\n" {
				t.Errorf("detail = %q, want %q", got.stdout, tt.want)
			}
		})
	}
}

func TestDoctorExitsWithTheFirstFailure(t *testing.T) {
	gitRepo(t, "")

	got := run(t, opts{api: fakeGitHub(t)}, "doctor", "--json")

	if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "no_github_remote" {
		t.Errorf("got %d %v, want the base repository failure before the credential one", got.code, e)
	}
}
