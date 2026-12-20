package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/auth"
	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

const secret = "ghm-test-secret-7f3a9c"

type fakeRun struct {
	code           output.ExitCode
	stdout, stderr string
}

// runWith runs args against the root with one more command, which newCmd
// builds for the app.
func runWith(t *testing.T, newCmd func(a *app) *cobra.Command, stdin string, interactive bool, args ...string) fakeRun {
	t.Helper()
	var out, errOut bytes.Buffer
	a := &app{io: output.IO{In: strings.NewReader(stdin), Out: &out, Err: &errOut, Interactive: interactive}}
	root := newRoot(a)
	cmd := newCmd(a)
	root.AddCommand(cmd)
	guardWrites(a, cmd)
	markRunErrors(cmd)
	code := a.execute(t.Context(), root, args)
	return fakeRun{code, out.String(), errOut.String()}
}

// burn is an irreversible command whose --peek flag only reads.
func burn(ran *bool) func(*app) *cobra.Command {
	return func(*app) *cobra.Command {
		cmd := &cobra.Command{
			Use:         "burn",
			Annotations: map[string]string{categoryKey: categoryIrreversible},
			RunE:        func(*cobra.Command, []string) error { *ran = true; return nil },
		}
		cmd.Flags().Bool("peek", false, "")
		_ = cmd.Flags().SetAnnotation("peek", categoryKey, []string{categoryRead})
		return cmd
	}
}

func TestIrreversibleCommandNeedsConsent(t *testing.T) {
	tests := []struct {
		name        string
		stdin       string
		interactive bool
		args        []string
		wantCode    output.ExitCode
		wantRan     bool
		wantStderr  string
	}{
		{"no terminal and no --yes", "y\n", false, []string{"burn"}, output.Usage, false, "--yes"},
		{"--yes", "", false, []string{"burn", "--yes"}, output.OK, true, ""},
		{"--dry-run", "", false, []string{"burn", "--dry-run"}, output.OK, true, ""},
		{"a flag that only reads", "", false, []string{"burn", "--peek"}, output.OK, true, ""},
		{"yes at the terminal", "y\n", true, []string{"burn"}, output.OK, true, "Continue? [y/N]"},
		{"no at the terminal", "n\n", true, []string{"burn"}, output.Usage, false, "cancelled"},
		{"nothing typed at the terminal", "", true, []string{"burn"}, output.Usage, false, "cancelled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ran bool

			got := runWith(t, burn(&ran), tt.stdin, tt.interactive, tt.args...)

			if got.code != tt.wantCode || ran != tt.wantRan || !strings.Contains(got.stderr, tt.wantStderr) {
				t.Errorf("got %d, ran %t, stderr %q; want %d, ran %t, stderr containing %q",
					got.code, ran, got.stderr, tt.wantCode, tt.wantRan, tt.wantStderr)
			}
		})
	}
}

// A command that asks later cannot forget to.
func TestWriteBeforeTheQuestionIsRefused(t *testing.T) {
	tests := []struct {
		name  string
		asks  bool
		args  []string
		stdin string
		code  output.ExitCode
		sent  int
	}{
		{"never asked", false, nil, "y\n", output.Unexpected, 0},
		{"answered yes", true, nil, "y\n", output.OK, 1},
		{"answered no", true, nil, "n\n", output.Usage, 0},
		{"--yes", false, []string{"--yes"}, "", output.OK, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeEnv(t)
			api, sent := issueAPI(t, http.StatusCreated)
			later := func(a *app) *cobra.Command {
				cmd := file(api)(a)
				cmd.Annotations = map[string]string{categoryKey: categoryIrreversible, asksLaterKey: ""}
				write := cmd.RunE
				cmd.RunE = func(cmd *cobra.Command, args []string) error {
					if tt.asks {
						if err := a.consent("Burn #1 and #2."); err != nil {
							return err
						}
					}
					return write(cmd, args)
				}
				return cmd
			}

			got := runWith(t, later, tt.stdin, true, append([]string{"file"}, tt.args...)...)

			if got.code != tt.code || len(sent()) != tt.sent {
				t.Errorf("got %d %q, sent %v", got.code, got.stderr, sent())
			}
			if asked := strings.HasPrefix(got.stderr, "Burn #1 and #2. Continue? [y/N] "); asked != tt.asks {
				t.Errorf("stderr = %q", got.stderr)
			}
		})
	}
}

func TestGitBeforeTheQuestionIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	a := &app{unconfirmed: true}
	if _, err := a.git(t.Context(), "init", "--quiet", dir); !errors.Is(err, errUnconfirmed) {
		t.Errorf("err = %v, want errUnconfirmed", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("git ran: stat = %v", err)
	}
}

type sentRequest struct {
	method, path, body, authorization string
}

// issueAPI answers POST /repos/o/r/issues with status and records what it
// was sent.
func issueAPI(t *testing.T, status int) (*httptest.Server, func() []sentRequest) {
	t.Helper()
	var mu sync.Mutex
	var sent []sentRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		sent = append(sent, sentRequest{r.Method, r.URL.Path, string(body), r.Header.Get("Authorization")})
		mu.Unlock()
		w.WriteHeader(status)
		fmt.Fprint(w, `{"html_url":"https://github.com/o/r/issues/1","message":"nope"}`)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []sentRequest { mu.Lock(); defer mu.Unlock(); return sent }
}

// file is a remote-write command that opens an issue through send.
func file(api *httptest.Server) func(*app) *cobra.Command {
	return func(a *app) *cobra.Command {
		cmd := &cobra.Command{
			Use:         "file",
			Annotations: map[string]string{categoryKey: categoryRemoteWrite},
			RunE: func(cmd *cobra.Command, _ []string) error {
				tok, err := authtestToken(cmd)
				if err != nil {
					return err
				}
				c, err := ghclient.New(tok, ghclient.WithURLs(api.URL+"/", api.URL+"/"))
				if err != nil {
					return err
				}
				a.log.Repo, a.log.Target = "o/r", "issue"
				var issue struct {
					HTMLURL string `json:"html_url"`
				}
				r := request{Method: http.MethodPost, Path: "repos/o/r/issues", Body: map[string]any{"title": "x & y"},
					Header: http.Header{"X-Test": {"never printed"}}}
				if _, err := a.send(cmd.Context(), c, r, &issue); err != nil {
					return err
				}
				a.log.Result.URL = issue.HTMLURL
				return nil
			},
		}
		output.BindObject[struct{}](cmd, nil)
		return cmd
	}
}

// writeEnv gives the test a git credential helper answering the secret and an
// empty state directory, and returns that directory's ghm folder.
func writeEnv(t *testing.T) string {
	t.Helper()
	authtest.Git(t, authtest.Helper(secret))
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	return filepath.Join(state, "ghm")
}

func auditLines(t *testing.T, dir string) []map[string]any {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	var lines []map[string]any
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), secret) || strings.Contains(string(data), "Bearer") || strings.Contains(string(data), "never printed") {
			t.Errorf("audit log leaks a header or the credential:\n%s", data)
		}
		for line := range strings.Lines(string(data)) {
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("%v: %q", err, line)
			}
			lines = append(lines, m)
		}
	}
	return lines
}

func TestSentWriteIsRecordedInTheAuditLog(t *testing.T) {
	dir := writeEnv(t)
	api, sent := issueAPI(t, http.StatusCreated)

	got := runWith(t, file(api), "", false, "file")

	if got.code != output.OK {
		t.Fatalf("got %d %q", got.code, got.stderr)
	}
	if s := sent(); len(s) != 1 || s[0].method != "POST" || s[0].path != "/repos/o/r/issues" || s[0].body != `{"title":"x & y"}`+"\n" {
		t.Errorf("sent %+v", s)
	}
	lines := auditLines(t, dir)
	if len(lines) != 1 {
		t.Fatalf("got %d audit lines, want 1", len(lines))
	}
	l := lines[0]
	result, _ := l["result"].(map[string]any)
	if l["repo"] != "o/r" || l["target"] != "issue" || result["status"] != 201.0 || result["url"] != "https://github.com/o/r/issues/1" ||
		l["time"] == nil || l["error"] != nil {
		t.Errorf("audit line = %v", l)
	}
	if cmd, _ := l["command"].([]any); len(cmd) != 1 || cmd[0] != "file" {
		t.Errorf("command = %v", l["command"])
	}
}

// go-github takes a 202 for an error, and does not decode its body.
func TestAcceptedWriteIsASuccess(t *testing.T) {
	dir := writeEnv(t)
	api, _ := issueAPI(t, http.StatusAccepted)

	got := runWith(t, file(api), "", false, "file")

	lines := auditLines(t, dir)
	if got.code != output.OK || len(lines) != 1 {
		t.Fatalf("got %d %q, %d audit lines", got.code, got.stderr, len(lines))
	}
	if result, _ := lines[0]["result"].(map[string]any); result["status"] != 202.0 || result["url"] != "https://github.com/o/r/issues/1" || lines[0]["error"] != nil {
		t.Errorf("audit line = %v", lines[0])
	}
}

func TestFailedWriteIsRecordedWithItsErrorKind(t *testing.T) {
	dir := writeEnv(t)
	api, _ := issueAPI(t, http.StatusNotFound)

	got := runWith(t, file(api), "", false, "file")

	lines := auditLines(t, dir)
	if got.code != output.NotFound || len(lines) != 1 {
		t.Fatalf("got %d, %d audit lines", got.code, len(lines))
	}
	if result, _ := lines[0]["result"].(map[string]any); result["status"] != 404.0 || lines[0]["error"] != "not_found" {
		t.Errorf("audit line = %v", lines[0])
	}
}

func TestDryRunPrintsThePlanAndSendsNothing(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"text", []string{"file", "--dry-run"}, "POST /repos/o/r/issues\n{\n  \"title\": \"x & y\"\n}\n"},
		{"JSON", []string{"file", "--dry-run", "--json"}, `{"operations":[{"method":"POST","path":"/repos/o/r/issues","body":{"title":"x & y"}}]}` + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeEnv(t)
			api, sent := issueAPI(t, http.StatusCreated)

			got := runWith(t, file(api), "", false, tt.args...)

			if got.code != output.OK || got.stdout != tt.want {
				t.Errorf("got %d %q, want %q", got.code, got.stdout, tt.want)
			}
			if s := sent(); len(s) != 0 {
				t.Errorf("sent %+v, want nothing", s)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("audit directory exists: %v", err)
			}
		})
	}
}

func TestAuditFailureOnlyWarns(t *testing.T) {
	writeEnv(t)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", blocker)
	api, sent := issueAPI(t, http.StatusCreated)

	got := runWith(t, file(api), "", false, "file")

	if got.code != output.OK || len(sent()) != 1 || !strings.Contains(got.stderr, "warning: could not write the audit log") {
		t.Errorf("got %d, sent %d, stderr %q", got.code, len(sent()), got.stderr)
	}
}

func authtestToken(cmd *cobra.Command) (auth.Token, error) {
	return auth.Fill(cmd.Context(), auth.Request{Host: "github.com"})
}
