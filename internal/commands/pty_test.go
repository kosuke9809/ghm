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
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/creack/pty"

	"github.com/kosuke9809/ghm/internal/commands"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

const (
	ptyAPI = "GHM_TEST_PTY_API"
	// ptyFast makes ghm go by a clock that runs ptySpeed times as fast.
	ptyFast  = "GHM_TEST_PTY_FAST"
	ptySpeed = 60
)

// With ptyAPI set this binary is ghm, so that a test can run it as a process
// of its own at a real terminal.
func init() {
	if url := os.Getenv(ptyAPI); url != "" {
		os.Unsetenv(ptyAPI)
		cfg := commands.Config{Version: "test", ClientOptions: []ghclient.Option{ghclient.WithURLs(url+"/", url+"/")}}
		if os.Getenv(ptyFast) != "" {
			cfg.Clock = &fakeClock{since: time.Now()}
		}
		os.Exit(int(commands.Run(context.Background(), output.System(), os.Args[1:], cfg)))
	}
}

// atTerminal runs ghm with a pseudo-terminal of the kind term as its stdin,
// stdout and stderr, and returns every byte that reached the terminal.
func atTerminal(t *testing.T, apiURL, term string, args ...string) string {
	t.Helper()
	cmd := ghmProcess(t, apiURL, term, args...)
	return inTerminal(t, cmd, func(string, io.Writer) {})
}

func ghmProcess(t *testing.T, apiURL, term string, args ...string) *exec.Cmd {
	if os.Getenv("XDG_STATE_HOME") != filepath.Join(os.Getenv("HOME"), "state") {
		t.Fatal("call gitRepo first: ghm would use the credential and the log of whoever runs the tests")
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = append(os.Environ(), ptyAPI+"="+apiURL, "TERM="+term)
	return cmd
}

// inTerminal runs cmd with a pseudo-terminal as those of its streams that are
// not set. It calls react with all that the terminal has seen each time that
// there is more, and with where a person would type.
func inTerminal(t *testing.T, cmd *exec.Cmd, react func(seen string, keys io.Writer)) string {
	t.Helper()
	master, terminal, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	if err := pty.Setsize(terminal, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	cmd.Stdin, cmd.Stderr = terminal, terminal
	if cmd.Stdout == nil {
		cmd.Stdout = terminal
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var seen bytes.Buffer
	read := make(chan struct{})
	go func() {
		defer close(read)
		chunk := make([]byte, 4096)
		for {
			n, err := master.Read(chunk)
			seen.Write(chunk[:n])
			if err != nil {
				// Linux ends this with an error, and macOS with the end of the file.
				return
			}
			react(seen.String(), master)
		}
	}()
	// A ghm that waits for a key which react never presses would take until the
	// time limit of all the tests, and not say what it showed.
	stuck := time.AfterFunc(2*time.Minute, func() { _ = cmd.Process.Kill() })
	_ = cmd.Wait()
	inTime := stuck.Stop()
	// Only once ghm has ended, since macOS drops what is unread when the last
	// one closes the terminal.
	terminal.Close()
	<-read
	if !inTime {
		t.Fatalf("ghm did not end; the terminal has seen %q", seen.String())
	}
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
		{waiting, "wait mergeable 7 --timeout 1s"},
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

		seen := atTerminal(t, api.URL, "xterm-256color", "wait", "mergeable", "7", "--timeout", "1s")

		if strings.Contains(seen, "\x1b[33m  pending \x1b[39m") != colored || !strings.Contains(seen, "  pending ") {
			t.Errorf("NO_COLOR=%s got %q", noColor, seen)
		}
	}
}

const leaveScreen = "\x1b[?1049l"

// liveScreen is what ghm showed on the alternate screen, and what it left on
// the terminal afterwards.
func liveScreen(t *testing.T, seen string) (shown, left string) {
	t.Helper()
	shown, left, over := strings.Cut(seen, leaveScreen)
	if !over || !strings.Contains(shown, "\x1b[?1049h") {
		t.Fatalf("no alternate screen, or never left: %q", seen)
	}
	return shown, strings.ReplaceAll(regexp.MustCompile("\x1b\\[[?0-9;>=]*[a-zA-Z]").ReplaceAllString(left, ""), "\r\n", "\n")
}

func TestWaitCITellsAPersonHowItEnded(t *testing.T) {
	githubRepo(t)
	slow := check("slow", "in_progress", "")
	for _, tt := range []struct {
		name    string
		changes []change
		key     string
		code    int
		left    string
	}{
		{"passed", []change{{30 * time.Second, ci(newSHA, "completed", check("fast", "completed", "success"), check("slow", "completed", "success"))}}, "", 0,
			"CI passed for #7 at 2222222: 2 passed\n"},
		{"failed", []change{{20 * time.Second, ci(newSHA, "in_progress", check("fast", "completed", "failure"), slow)}}, "", 8,
			"CI failed for #7 at 2222222\n\n✗ fast failed\n  not a GitHub Actions job; its log is on the external service at https://ci.example/fast\n\nStill running: slow\n\nShow more of the log:  ghm ci logs 7\n"},
		{"timed out", nil, "", 124,
			"Gave up before CI finished for #7 at 2222222\n\nStill running: fast\nStill running: slow\n\nKeep waiting:  ghm wait ci 7 --timeout 1m\n"},
		{"stopped", nil, "q", 1,
			"Stopped before CI finished for #7 at 2222222\n\nStill running: fast\nStill running: slow\n\nKeep waiting:  ghm wait ci 7 --timeout 1m\n"},
		{"stopped with Ctrl+C", nil, "\x03", 1,
			"Stopped before CI finished for #7 at 2222222\n\nStill running: fast\nStill running: slow\n\nKeep waiting:  ghm wait ci 7 --timeout 1m\n"},
		{"in conflict", []change{{20 * time.Second, func(g *ciWorld) { g.mergeable = "dirty" }}}, "", 9,
			"pull request #7 has conflicts with main, and GitHub starts no CI until they are resolved\nhint: merge main into the branch, resolve the conflicts and push, then run the same command again\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeClock{runs: true}
			api := waitAPI(t, clock, append([]change{{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("fast", "in_progress", ""), slow))}}, tt.changes...)...)
			cmd := ghmProcess(t, api.URL, "xterm-256color", "wait", "ci", "7", "--timeout", "1m")
			cmd.Env = append(cmd.Env, ptyFast+"=1", "NO_COLOR=1")
			typed := false

			seen := inTerminal(t, cmd, func(seen string, keys io.Writer) {
				if !typed && tt.key != "" && strings.Contains(seen, "slow") {
					typed = true
					_, _ = io.WriteString(keys, tt.key)
				}
			})

			shown, left := liveScreen(t, seen)
			if cmd.ProcessState.ExitCode() != tt.code || left != tt.left || !strings.Contains(shown, "slow") {
				t.Errorf("got %d\n%s\nwant %d\n%s\nshown %q", cmd.ProcessState.ExitCode(), left, tt.code, tt.left, shown)
			}
		})
	}
}

func TestWaitCIShowsAPersonProgressWhileItsOutputGoesElsewhere(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{runs: true}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("fast", "in_progress", "")))},
		change{20 * time.Second, ci(newSHA, "completed", check("fast", "completed", "failure"))})
	cmd := ghmProcess(t, api.URL, "xterm-256color", "wait", "ci", "7", "--timeout", "1m")
	cmd.Env = append(cmd.Env, ptyFast+"=1")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout

	shown, left := liveScreen(t, inTerminal(t, cmd, func(string, io.Writer) {}))

	if want := "state:\tfailed\nhead_sha:\t" + newSHA + "\nchecks:\t1 fail\n"; stdout.String() != want || left != "1 of 1 checks failed\n" || !strings.Contains(shown, "fast") {
		t.Errorf("stdout %q, left %q, shown %q", stdout.String(), left, shown)
	}
}

// The kernel stops a process in the background that sets up the terminal.
func TestWaitCIInTheBackgroundLeavesTheTerminalAlone(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{runs: true}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("fast", "in_progress", "")))},
		change{40 * time.Second, ci(newSHA, "completed", check("fast", "completed", "success"))})
	cmd := exec.CommandContext(t.Context(), "bash", "-c", `set -m; "$0" "$@" & wait $!`, os.Args[0], "wait", "ci", "7", "--timeout", "3m")
	cmd.Env = append(os.Environ(), ptyAPI+"="+api.URL, "TERM=xterm-256color", ptyFast+"=1", "NO_COLOR=1")

	seen := inTerminal(t, cmd, func(string, io.Writer) {})

	if cmd.ProcessState.ExitCode() != 0 || strings.Contains(seen, "\x1b") || !strings.Contains(seen, "state:\tpassed\r\n") {
		t.Errorf("got %d, %q", cmd.ProcessState.ExitCode(), seen)
	}
}

func TestNothingThatOthersWroteControlsTheLiveScreen(t *testing.T) {
	githubRepo(t)
	for _, tt := range []struct {
		args    string
		changes []change
	}{
		{"wait ci 7 --timeout 1s", nil},
		{"ci watch 7 --interval 1", []change{{2 * time.Second, ci(newSHA, "completed", check("test", "completed", "failure"))}}},
	} {
		t.Run(tt.args, func(t *testing.T) {
			clock := &fakeClock{}
			if tt.changes != nil {
				clock.since = time.Now().Add(-time.Second)
			}
			api := waitAPI(t, clock, append([]change{{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")), more(`,"state":"closed"`))}}, tt.changes...)...)

			seen := atTerminal(t, hostileProxy(t, api.URL), "xterm-256color", strings.Fields(tt.args)...)

			liveScreen(t, seen)
			if !strings.Contains(seen, "^[]0;owned^[") {
				t.Errorf("the hostile text did not get there, so this shows nothing: %q", seen)
			}
			for _, obeyed := range []string{"\x1b]52", "\x1b]0;", "\x1b[8m", "\a", "\u009b", "\u202e", "\u2066"} {
				if strings.Contains(seen, obeyed) {
					t.Errorf("%q reached the terminal in %q", obeyed, seen)
				}
			}
		})
	}
}
