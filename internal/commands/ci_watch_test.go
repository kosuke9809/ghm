package commands_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
)

// aFailureThenTheRest is a push whose fast check fails at once, while the slow
// one takes 60 seconds.
func aFailureThenTheRest() []change {
	fast := check("fast", "completed", "failure").asRequired()
	return []change{
		{0, headIs(newSHA)},
		{5 * time.Second, ci(newSHA, "in_progress", check("fast", "queued", "").asRequired(), check("slow", "queued", ""))},
		{20 * time.Second, ci(newSHA, "in_progress", fast, check("slow", "in_progress", ""))},
		{60 * time.Second, ci(newSHA, "completed", fast, check("slow", "completed", "success"))},
	}
}

func TestCIWatchGoesOnUntilEveryCheckHasFinished(t *testing.T) {
	githubRepo(t)
	for _, tt := range []struct {
		args []string
		ends time.Duration
	}{
		{[]string{"ci", "watch", "7"}, 60 * time.Second},
		{[]string{"pr", "checks", "7", "--watch"}, 60 * time.Second},
		{[]string{"ci", "status", "7", "--watch", "--interval", "7"}, 63 * time.Second},
		{[]string{"ci", "watch", "7", "--fail-fast"}, 20 * time.Second},
		{[]string{"pr", "checks", "7", "--watch", "--fail-fast", "-i", "15"}, 30 * time.Second},
		{[]string{"run", "watch"}, 60 * time.Second},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			clock := &fakeClock{}

			got := run(t, opts{api: waitAPI(t, clock, aFailureThenTheRest()...).Server, clock: clock}, tt.args...)

			if got.code != output.CIFailed || clock.elapsed() != tt.ends || !strings.Contains(got.stderr, "of 2 checks failed") {
				t.Errorf("got %d after %s, want 8 after %s\n%s", got.code, clock.elapsed(), tt.ends, got.stderr)
			}
		})
	}
}

func TestCIWatchEndsOnlyWhenNoMoreChecksAreDue(t *testing.T) {
	githubRepo(t)
	for _, tt := range []struct {
		name    string
		changes []change
		code    output.ExitCode
		ends    time.Duration
	}{
		{"a check appears after the first has passed", []change{
			{0, both(headIs(newSHA), ci(newSHA, "completed", check("fast", "completed", "success")))},
			{6 * time.Second, ci(newSHA, "in_progress", check("fast", "completed", "success"), check("slow", "in_progress", ""))},
			{50 * time.Second, ci(newSHA, "completed", check("fast", "completed", "success"), check("slow", "completed", "failure"))},
		}, output.CIFailed, 50 * time.Second},
		{"a check appears after the first has failed", []change{
			{0, both(headIs(newSHA), ci(newSHA, "completed", check("fast", "completed", "failure")))},
			{15 * time.Second, ci(newSHA, "in_progress", check("fast", "completed", "failure"), check("slow", "in_progress", ""))},
			{50 * time.Second, ci(newSHA, "completed", check("fast", "completed", "failure"), check("slow", "completed", "success"))},
		}, output.CIFailed, 50 * time.Second},
		{"a job waits for another", []change{
			{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("build", "completed", "success")))},
			{40 * time.Second, ci(newSHA, "completed", check("build", "completed", "success"), check("deploy", "completed", "success"))},
		}, output.OK, 40 * time.Second},
		{"there are none", []change{{0, headIs(newSHA)}}, output.OK, 30 * time.Second},
		{"an old pull request", []change{{0, both(headIs(newSHA), ci(newSHA, "completed", check("a", "completed", "success")))}, {0, func(g *ciWorld) { g.updated = -time.Hour }}}, output.OK, 0},
		{"a conflict", []change{{0, both(headIs(newSHA), func(g *ciWorld) { g.mergeable = "dirty" })}}, output.Unmet, 0},
		{"a push while watching", []change{
			{0, both(headIs(oldSHA), ci(oldSHA, "in_progress", check("a", "in_progress", "")))},
			{20 * time.Second, both(headIs(newSHA), ci(newSHA, "in_progress", check("a", "in_progress", "")))},
			{60 * time.Second, ci(newSHA, "completed", check("a", "completed", "success"))},
		}, output.OK, 60 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeClock{}

			got := run(t, opts{api: waitAPI(t, clock, tt.changes...).Server, clock: clock}, "ci", "watch", "7")

			if got.code != tt.code || clock.elapsed() != tt.ends {
				t.Errorf("got %d after %s, want %d after %s\n%s", got.code, clock.elapsed(), tt.code, tt.ends, got.stderr)
			}
		})
	}
}

func TestCIWatchFailFastDoesNotJudgeTheCommitBeforeAPush(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(headIs(oldSHA), ci(oldSHA, "completed", check("a", "completed", "failure")), func(g *ciWorld) { g.pushed = newSHA })},
		change{2 * time.Second, both(headIs(newSHA), ci(newSHA, "completed", check("a", "completed", "success")))})

	got := run(t, opts{api: api.Server, clock: clock}, "ci", "watch", "7", "--fail-fast", "--interval", "3")

	if got.code != output.OK || !strings.Contains(got.stderr, "2222222 pass CI / a") {
		t.Errorf("got %d\n%s", got.code, got.stderr)
	}
}

func TestCIWatchNamesACheckOnceThoughItsRunComesLate(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	a := check("a", "queued", "")
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), func(g *ciWorld) { g.commits[newSHA] = commitCI{checks: []checkRunOf{a}} })},
		change{5 * time.Second, ci(newSHA, "queued", a)},
		change{40 * time.Second, ci(newSHA, "completed", check("a", "completed", "success"))})

	if got := run(t, opts{api: api.Server, clock: clock}, "ci", "watch", "7"); got.stderr != "2222222 pending a\n2222222 pass CI / a\n" {
		t.Errorf("got %d\n%s", got.code, got.stderr)
	}
}

func TestCIWatchRequiredShowsOnlyRequiredChecks(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}

	got := run(t, opts{api: waitAPI(t, clock, aFailureThenTheRest()...).Server, clock: clock}, "ci", "watch", "7", "--required", "--json", "name")

	if got.code != output.CIFailed || got.stdout != `[{"name":"fast"}]`+"\n" {
		t.Errorf("got %d %s%s", got.code, got.stdout, got.stderr)
	}
}

func TestCIWatchAwayFromATerminalWritesOnlyChanges(t *testing.T) {
	githubRepo(t)
	watch := func(o opts, args ...string) result {
		clock := &fakeClock{}
		o.api, o.clock = waitAPI(t, clock, aFailureThenTheRest()...).Server, clock
		return run(t, o, append([]string{"ci", "watch", "7"}, args...)...)
	}
	changes := "2222222 pending CI / fast\n2222222 pending CI / slow\n2222222 fail CI / fast\n2222222 pass CI / slow\n"
	rows := `[{"name":"fast","bucket":"fail"},{"name":"slow","bucket":"pass"}]` + "\n"

	text := watch(opts{})
	if text.stderr != changes+"1 of 2 checks failed\n" || !strings.HasPrefix(text.stdout, "NAME  BUCKET") || strings.Count(text.stdout, "\n") != 3 {
		t.Errorf("stdout:\n%s\nstderr:\n%s", text.stdout, text.stderr)
	}
	// Whoever reads the JSON error from stderr must not find anything else there.
	piped := watch(opts{}, "--json", "name,bucket")
	if piped.stdout != rows || jsonError(t, piped.stderr)["kind"] != "ci_failed" {
		t.Errorf("--json: stdout %q, stderr %q", piped.stdout, piped.stderr)
	}
	seen := watch(opts{errTerminal: true, terminal: true}, "--json", "name,bucket")
	if seen.stdout != rows || !strings.HasPrefix(seen.stderr, changes) {
		t.Errorf("--json at a terminal: stdout %q, stderr %q", seen.stdout, seen.stderr)
	}
	for _, got := range []result{text, piped, seen} {
		if strings.Contains(got.stdout+got.stderr, "\x1b") {
			t.Errorf("got an escape sequence: %q %q", got.stdout, got.stderr)
		}
	}
}

func TestCIWatchTellsAPersonHowItEnded(t *testing.T) {
	githubRepo(t)
	for _, tt := range []struct {
		name, args, key string
		code            int
		left            string
	}{
		{"to the end", "ci watch 7", "", 8,
			"CI failed for #7 at 2222222\n\n✗ fast failed\n  not a GitHub Actions job; its log is on the external service at https://ci.example/fast\n\nShow more of the log:         ghm ci logs 7\nRun the failed checks again:  ghm ci rerun 7\n"},
		{"as gh spells it", "pr checks 7 --watch --fail-fast -R o/r", "", 8,
			"CI failed for #7 at 2222222\n\n✗ fast failed\n  not a GitHub Actions job; its log is on the external service at https://ci.example/fast\n\nStill running: slow\n\nShow more of the log:  ghm ci logs 7 --repo o/r\n"},
		{"stopped", "ci watch 7 --interval 5", "q", 1,
			"Stopped before CI finished for #7 at 2222222\n\nStill queued: fast\nStill queued: slow\n\nKeep waiting:  ghm ci watch 7 --interval 5\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeClock{since: time.Now()}
			api := waitAPI(t, clock, aFailureThenTheRest()...)
			cmd := ghmProcess(t, api.URL, "xterm-256color", strings.Fields(tt.args)...)
			cmd.Env = append(cmd.Env, ptySince+"="+clock.since.Format(time.RFC3339Nano), "NO_COLOR=1")
			typed := false

			seen := inTerminal(t, cmd, func(seen string, keys io.Writer) {
				if !typed && tt.key != "" && strings.Contains(seen, "slow") {
					typed = true
					_, _ = io.WriteString(keys, tt.key)
				}
			})

			shown, left := liveScreen(t, seen)
			if cmd.ProcessState.ExitCode() != tt.code || left != tt.left {
				t.Errorf("got %d\n%s\nwant %d\n%s", cmd.ProcessState.ExitCode(), left, tt.code, tt.left)
			}
			if tt.args == "ci watch 7" && !strings.Contains(shown, "external service") {
				t.Errorf("the reason of the failure did not show while the other check ran: %q", shown)
			}
		})
	}
}

func TestCIWatchAddsLinesToADumbTerminal(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{since: time.Now()}
	cmd := ghmProcess(t, waitAPI(t, clock, aFailureThenTheRest()...).URL, "dumb", "ci", "watch", "7")
	cmd.Env = append(cmd.Env, ptySince+"="+clock.since.Format(time.RFC3339Nano))

	seen := inTerminal(t, cmd, func(string, io.Writer) {})

	if strings.Contains(seen, "\x1b") || !strings.HasPrefix(seen, "2222222 pending CI / fast\r\n") || !strings.HasSuffix(seen, "1 of 2 checks failed\r\n") {
		t.Errorf("got %q", seen)
	}
}

// interruptingClock cancels what sleeps on it, as Ctrl+C does.
type interruptingClock struct {
	fakeClock
	cancel context.CancelFunc
}

func (c *interruptingClock) Sleep(ctx context.Context, d time.Duration) error {
	c.cancel()
	return c.fakeClock.Sleep(ctx, d)
}

func TestCIWatchPutsUpWithAnOutage(t *testing.T) {
	githubRepo(t)
	down := func(g *ciWorld) {
		g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
	}
	for _, tt := range []struct {
		name string
		back time.Duration
		code output.ExitCode
		ends time.Duration
	}{
		{"a short one", 4 * time.Minute, output.OK, 4*time.Minute + 10*time.Second},
		{"a long one", time.Hour, output.Unexpected, 5 * time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("a", "in_progress", "")))},
				change{10 * time.Second, down},
				change{10*time.Second + tt.back, func(g *ciWorld) { g.broken = nil; ci(newSHA, "completed", check("a", "completed", "success"))(g) }})

			got := run(t, opts{api: api.Server, clock: clock}, "ci", "watch", "7")

			if got.code != tt.code || clock.elapsed() != tt.ends || strings.Count(got.stderr, "; trying again\n") != 1 {
				t.Errorf("got %d after %s\n%s", got.code, clock.elapsed(), got.stderr)
			}
		})
	}
}

func TestWatchRejectsFlagsThatMakeNoSense(t *testing.T) {
	githubRepo(t)
	for _, args := range [][]string{
		{"ci", "watch", "7", "--interval", "0"}, {"run", "watch", "x"}, {"pr", "checks", "7", "--interval", "5"}, {"ci", "status", "7", "--fail-fast"},
	} {
		if got := run(t, opts{}, args...); got.code != output.Usage || got.stdout != "" {
			t.Errorf("%v: got %d %s", args, got.code, got.stderr)
		}
	}
}

func TestRunWatchFollowsOneRun(t *testing.T) {
	githubRepo(t)
	for _, tt := range []struct {
		name, conclusion, job string
		code                  output.ExitCode
	}{
		{"it passes", "success", "success", output.OK},
		{"it fails", "failure", "failure", output.CIFailed},
		{"it may fail", "success", "failure", output.OK},
		{"its file is invalid", "startup_failure", "", output.CIFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeClock{}
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				status, conclusion, job := "in_progress", "", ""
				if clock.elapsed() >= 9*time.Second {
					status, conclusion, job = "completed", tt.conclusion, tt.job
				}
				switch {
				case r.URL.Path == "/repos/o/r/actions/runs/1":
					fmt.Fprintf(w, `{"id":1,"name":"CI","head_sha":%q,"status":%q,"conclusion":%s}`, newSHA, status, nullable(conclusion))
				case r.URL.Path == "/repos/o/r/actions/runs/1/jobs" && tt.job == "":
					fmt.Fprint(w, `{"jobs":[]}`)
				case r.URL.Path == "/repos/o/r/actions/runs/1/jobs":
					fmt.Fprintf(w, `{"jobs":[{"id":1,"name":"test","status":%q,"conclusion":%s}]}`, status, nullable(job))
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
			}))
			t.Cleanup(api.Close)

			got := run(t, opts{api: api, clock: clock}, "run", "watch", "1", "--exit-status", "--json", "name,bucket")

			if got.code != tt.code || clock.elapsed() != 9*time.Second {
				t.Errorf("got %d after %s: %s", got.code, clock.elapsed(), got.stderr)
			}
			if rows := decode[[]map[string]string](t, got.stdout); len(rows) != 1 {
				t.Errorf("got %v", rows)
			}
		})
	}
}

func TestWatchFieldsAreThoseOfCIStatus(t *testing.T) {
	githubRepo(t)
	world := []change{{0, both(headIs(newSHA), ci(newSHA, "completed", check("a", "completed", "success")))}}
	keys := func(args ...string) []string {
		clock := &fakeClock{}
		got := run(t, opts{api: waitAPI(t, clock, world...).Server, clock: clock}, append(args, "--json", "--jq", ".[0]|keys")...)
		return decode[[]string](t, got.stdout)
	}

	if status, watch := keys("ci", "status", "7"), keys("ci", "watch", "7"); !reflect.DeepEqual(status, watch) {
		t.Errorf("ci status has %v, ci watch %v", status, watch)
	}
}
