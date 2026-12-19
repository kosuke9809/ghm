package auth_test

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth"
	"github.com/kosuke9809/ghm/internal/auth/authtest"
)

const secret = "ghm-test-secret-7f3a9c"

const loggingHelper = `#!/bin/sh
echo "action=$1 GCM_INTERACTIVE=$GCM_INTERACTIVE GIT_TERMINAL_PROMPT=$GIT_TERMINAL_PROMPT" >> "$HELPER_LOG"
cat >> "$HELPER_LOG"
if [ "$1" = get ]; then
	echo username=ghm-test
	echo "password=$HELPER_PASSWORD"
fi
`

func useLoggingHelper(t *testing.T, password string) (log string) {
	t.Helper()
	log = filepath.Join(t.TempDir(), "helper.log")
	t.Setenv("HELPER_LOG", log)
	t.Setenv("HELPER_PASSWORD", password)
	authtest.Git(t, loggingHelper)
	return log
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func TestFillReadsPasswordWithoutPromptingOrStoring(t *testing.T) {
	t.Setenv("GCM_INTERACTIVE", "always")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	log := useLoggingHelper(t, secret)

	tok, err := auth.Fill(t.Context(), auth.Request{Host: "github.com", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "https://api.github.com/user", nil)
	tok.SetAuthHeader(req)
	if got, want := req.Header.Get("Authorization"), "Bearer "+secret; got != want {
		t.Errorf("Authorization = %q, want %q", got, want)
	}

	got := readLog(t, log)
	for _, want := range []string{
		"action=get GCM_INTERACTIVE=never GIT_TERMINAL_PROMPT=0\n",
		"host=github.com\n",
		"username=alice\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("helper log lacks %q:\n%s", want, got)
		}
	}
	for line := range strings.Lines(got) {
		if strings.HasPrefix(line, "action=") && !strings.HasPrefix(line, "action=get ") {
			t.Errorf("helper ran %q, want only get", line)
		}
	}
}

func TestFillWithoutUsernameLetsHelperChoose(t *testing.T) {
	log := useLoggingHelper(t, secret)

	if _, err := auth.Fill(t.Context(), auth.Request{Host: "github.com"}); err != nil {
		t.Fatal(err)
	}

	if got := readLog(t, log); strings.Contains(got, "username=") {
		t.Errorf("helper got a username:\n%s", got)
	}
}

func TestFillNeverRunsAskpass(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "askpass.log")
	askpass := filepath.Join(dir, "askpass.sh")
	script := "#!/bin/sh\necho \"$1\" >> '" + log + "'\necho " + secret + "\n"
	if err := os.WriteFile(askpass, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ASKPASS", askpass)
	t.Setenv("SSH_ASKPASS", askpass)
	authtest.Git(t, "")

	_, err := auth.Fill(t.Context(), auth.Request{Host: "github.com"})

	if !errors.Is(err, auth.ErrNoCredential) {
		t.Errorf("err = %v, want ErrNoCredential", err)
	}
	if got := readLog(t, log); got != "" {
		t.Errorf("askpass was run:\n%s", got)
	}
}

func TestFillFailuresNeverRevealSecret(t *testing.T) {
	for _, tc := range []struct {
		name   string
		helper string
	}{
		{"no helper", ""},
		{"empty password", "#!/bin/sh\ncat >/dev/null\nprintf 'username=u\\npassword=\\n'\n"},
		{"garbage and password-like lines", "#!/bin/sh\ncat >/dev/null\n" +
			"echo 'garbage " + secret + "'\n" +
			"echo 'Password: " + secret + "'\n" +
			"echo 'password=" + secret + "'\n" +
			"echo '" + secret + "' >&2\n"},
		{"unknown keys only", "#!/bin/sh\ncat >/dev/null\nprintf 'username=u\\npasswd=" + secret + "\\n'\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			authtest.Git(t, tc.helper)
			stderr := captureStderr(t)

			tok, err := auth.Fill(t.Context(), auth.Request{Host: "github.com"})

			if !errors.Is(err, auth.ErrNoCredential) {
				t.Fatalf("err = %v, want ErrNoCredential", err)
			}
			for _, s := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err), stderr()} {
				if strings.Contains(s, secret) {
					t.Errorf("secret leaked: %q", s)
				}
			}
			if tok != (auth.Token{}) {
				t.Errorf("got a token alongside the error")
			}
		})
	}
}

func TestFillRejectsNewlineInRequest(t *testing.T) {
	log := useLoggingHelper(t, secret)

	_, err := auth.Fill(t.Context(), auth.Request{Host: "github.com", Username: "alice\nhost=evil.example"})

	if err == nil {
		t.Fatal("Fill accepted a username with a newline")
	}
	if got := readLog(t, log); got != "" {
		t.Errorf("helper was run:\n%s", got)
	}
}

func captureStderr(t *testing.T) func() string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = f
	t.Cleanup(func() { os.Stderr = orig })
	return func() string {
		os.Stderr = orig
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}
