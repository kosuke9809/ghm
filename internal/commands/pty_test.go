package commands_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/creack/pty"

	"github.com/kosuke9809/ghm/internal/commands"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

const ptyAPI = "GHM_TEST_PTY_API"

// With ptyAPI set this binary is ghm, so that a test can run it as a process
// of its own at a real terminal.
func init() {
	if url := os.Getenv(ptyAPI); url != "" {
		os.Unsetenv(ptyAPI)
		cfg := commands.Config{Version: "test", ClientOptions: []ghclient.Option{ghclient.WithURLs(url+"/", url+"/")}}
		os.Exit(int(commands.Run(context.Background(), output.System(), os.Args[1:], cfg)))
	}
}

// atTerminal runs ghm with a pseudo-terminal of the kind term as its stdin,
// stdout and stderr, and returns every byte that reached the terminal.
func atTerminal(t *testing.T, apiURL, term string, args ...string) string {
	t.Helper()
	master, terminal, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(terminal, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = append(os.Environ(), ptyAPI+"="+apiURL, "TERM="+term)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = terminal, terminal, terminal
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var seen bytes.Buffer
	read := make(chan struct{})
	go func() {
		// Linux ends this with an error, and macOS with the end of the file.
		_, _ = io.Copy(&seen, master)
		close(read)
	}()
	_ = cmd.Wait()
	// Only once ghm has ended, since macOS drops what is unread when the last
	// one closes the terminal.
	terminal.Close()
	<-read
	return seen.String()
}

// hostile sets the clipboard and the window title, moves the cursor, clears
// the screen, colors and hides text, and turns the reading order around.
const hostile = "\x1b]52;c;ZXZpbA==\x07\x1b]0;owned\x1b\\\x1b[1A\x1b[2K\x1b[2J\x1b[8m\u009b31m\r\b\x7f\u202eevil\u2066 👩‍💻 日本語 "

// hostileProxy is api with hostile, and a long text, in everything that people
// can write.
func hostileProxy(t *testing.T, api string) string {
	t.Helper()
	written := []string{"title", "body", "bodyText", "name", "description", "message", "login", "path", "displayTitle", "display_title", "headRefName",
		"baseRefName", "ref", "diffHunk", "fragment", "filename", "patch"}
	var spoil func(key string, v any) any
	spoil = func(key string, v any) any {
		switch v := v.(type) {
		case string:
			if slices.Contains(written, key) {
				return hostile + v + hostile + strings.Repeat("long ", 100)
			}
		case []any:
			for i := range v {
				v[i] = spoil(key, v[i])
			}
		case map[string]any:
			for k := range v {
				v[k] = spoil(k, v[k])
			}
		}
		return v
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, api+r.URL.RequestURI(), r.Body)
		req.Header = r.Header.Clone()
		req.Header.Del("Accept-Encoding")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		var v any
		if json.Unmarshal(body, &v) == nil {
			body, _ = json.Marshal(spoil("", v))
		} else {
			body = append(body, hostile...)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	}))
	t.Cleanup(proxy.Close)
	return proxy.URL
}

// ownSequences are those that ghm itself writes: one word in the color of its
// outcome, the colors of pr diff, and the screens of ci watch and wait.
var ownSequences = regexp.MustCompile(`\x1b\[3[1235]m *\w+ *\x1b\[39m|\x1b\[(1;37|32|31)?m|\x1b\[\?1049[hl]|\x1b\[H\x1b\[J|\r\x1b\[J(\x1b\[\?7l)?|\x1b\[\?7h\x1b\[\d+A\r`)

// lineEnds are "\n" and "\r\n" with the "\r" that a terminal adds.
var lineEnds = regexp.MustCompile(`\r+\n`)

func requireHarmless(t *testing.T, seen string) {
	t.Helper()
	if !strings.Contains(seen, "owned") {
		t.Errorf("the hostile text did not get there, so this shows nothing:\n%q", seen)
	}
	if !utf8.ValidString(seen) {
		t.Errorf("not UTF-8: %q", seen)
	}
	rest := lineEnds.ReplaceAllString(ownSequences.ReplaceAllString(seen, ""), "\n")
	for i, r := range rest {
		if r != '\n' && r != '\t' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			t.Fatalf("%U reached the terminal in %q", r, rest[max(0, i-40):min(len(rest), i+40)])
		}
	}
}

func TestNothingThatOthersWroteControlsTheTerminal(t *testing.T) {
	pr := func(t *testing.T) string { return prAPI(t, "", prViewNode).URL }
	issue := func(t *testing.T) string {
		return issueAPI(t, data(`{"repository":{"issue":`+issueViewNode+`}}`)).URL
	}
	diff := func(t *testing.T) string { return diffAPI(t, http.StatusOK, prDiff).URL }
	refusal := func(t *testing.T) string {
		return graphQL(t, func(gqlCall) string { return gqlError("FORBIDDEN") }).URL
	}
	checks := func(t *testing.T) string { return checksAPI(t, jobCheck("test", "FAILURE", 1)).URL }
	waiting := func(t *testing.T) string {
		return waitAPI(t, &fakeClock{}, change{0, headIs(newSHA)}, change{0, ci(newSHA, "in_progress", check("test", "in_progress", ""))}).URL
	}
	contextOf7 := func(t *testing.T) string {
		return contextAPI(t, contextWorld{body: "Because.", files: []string{changedFileJSON("a.go", "modified", "@@")},
			threads: []string{reviewThread("T1", false)}}).api.URL
	}
	for _, tt := range []struct {
		api  func(*testing.T) string
		args string
	}{
		{pr, "pr view 7 --comments"},
		{pr, "pr view 7 --json title,body"},
		{pr, "pr view 7 --json body --jq .body"},
		{issue, "issue view 5 --comments"},
		{diff, "pr diff 7"},
		{diff, "pr diff 7 --color never"},
		{checks, "ci status 7"},
		{contextOf7, "pr context 7 --diff"},
		{waiting, "wait ci 7 --timeout 1s"},
		{refusal, "pr view 7"},
	} {
		t.Run(tt.args, func(t *testing.T) {
			githubRepo(t)

			requireHarmless(t, atTerminal(t, hostileProxy(t, tt.api(t)), "xterm-256color", strings.Fields(tt.args)...))
		})
	}
}

func TestWaitDoesNotRedrawADumbTerminal(t *testing.T) {
	githubRepo(t)
	api := waitAPI(t, &fakeClock{}, change{0, headIs(newSHA)}, change{0, ci(newSHA, "in_progress", check("test", "in_progress", ""))})

	seen := atTerminal(t, api.URL, "dumb", "wait", "ci", "7", "--timeout", "1s")

	if strings.Contains(seen, "\x1b") || !strings.HasPrefix(seen, "2222222 pending (1 pending)\r\n") {
		t.Errorf("got %q", seen)
	}
}

func TestOnlyATerminalThatWantsColorsGetsThem(t *testing.T) {
	githubRepo(t)
	api := checksAPI(t, checkRun("test", "COMPLETED", "FAILURE", true, "2026-01-01T00:00:00Z"))
	for _, tt := range []struct {
		term, noColor string
		colored       bool
	}{{"xterm-256color", "", true}, {"xterm-256color", "1", false}, {"dumb", "", false}} {
		t.Setenv("NO_COLOR", tt.noColor)

		seen := atTerminal(t, api.URL, tt.term, "ci", "status", "7")

		if strings.Contains(seen, "\x1b[31mfail") != tt.colored || strings.Contains(seen, "\x1b") != tt.colored || !strings.Contains(seen, "fail") {
			t.Errorf("TERM=%s NO_COLOR=%s got %q", tt.term, tt.noColor, seen)
		}
	}
}

func TestWaitColorsWhatStatesTheChecksAreIn(t *testing.T) {
	githubRepo(t)
	api := waitAPI(t, &fakeClock{}, change{0, headIs(newSHA)}, change{0, ci(newSHA, "in_progress", check("test", "in_progress", ""))})
	for noColor, colored := range map[string]bool{"": true, "1": false} {
		t.Setenv("NO_COLOR", noColor)

		seen := atTerminal(t, api.URL, "xterm-256color", "wait", "ci", "7", "--timeout", "1s")

		if strings.Contains(seen, "\x1b[33m  pending \x1b[39m") != colored || !strings.Contains(seen, "  pending ") {
			t.Errorf("NO_COLOR=%s got %q", noColor, seen)
		}
	}
}
