package commands_test

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
)

type waitedMergeable struct {
	Number         int
	State          string
	MergeableState string `json:"mergeable_state"`
	HeadSHA        string `json:"head_sha"`
	ElapsedSeconds int    `json:"elapsed_seconds"`
	Checks         []checkRowJSON
}

func waitMergeable(t *testing.T, clock *fakeClock, api *waitServer, args ...string) (result, waitedMergeable) {
	t.Helper()
	got := run(t, opts{api: api.Server, clock: clock}, append([]string{"wait", "mergeable", "--json"}, args...)...)
	if got.stdout == "" {
		return got, waitedMergeable{}
	}
	return got, decode[waitedMergeable](t, got.stdout)
}

func mergeable(state string) func(*ciWorld) { return func(g *ciWorld) { g.mergeable = state } }

func more(members string) func(*ciWorld) { return func(g *ciWorld) { g.more = members } }

func TestWaitMergeableSucceedsOnceClean(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), mergeable("unknown"))},
		change{5 * time.Second, both(mergeable("unstable"), ci(newSHA, "in_progress", check("test", "in_progress", "")))},
		change{55 * time.Second, both(mergeable("clean"), ci(newSHA, "completed", check("test", "completed", "success")))},
	)

	got, w := waitMergeable(t, clock, api, "7", "--timeout", "10m")

	want := waitedMergeable{Number: 7, State: "mergeable", MergeableState: "clean", HeadSHA: newSHA, ElapsedSeconds: 60, Checks: []checkRowJSON{{"test", "SUCCESS", "pass"}}}
	if got.code != output.OK || got.stderr != "" || !reflect.DeepEqual(w, want) {
		t.Errorf("got %d %q\n%+v, want\n%+v", got.code, got.stderr, w, want)
	}
}

// Until its checks appear, a commit that was just pushed looks clean.
func TestWaitMergeableDoesNotTrustCleanBeforeChecksAppear(t *testing.T) {
	passed := check("test", "completed", "success")
	tests := map[string]func(*ciWorld){
		"no checks": func(*ciWorld) {},
		// Such as a status that another app sets at once, or the checks of the
		// push that came before the pull request.
		"some checks": ci(newSHA, "completed", passed),
	}
	for name, atFirst := range tests {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), mergeable("clean"), atFirst)},
				change{6 * time.Second, both(mergeable("unstable"), ci(newSHA, "in_progress", passed, check("lint", "in_progress", "")))},
				change{20 * time.Second, both(mergeable("unstable"), ci(newSHA, "completed", passed, check("lint", "completed", "failure")))},
			)

			got, w := waitMergeable(t, clock, api, "7", "--timeout", "10m")

			if got.code != output.Unmet || w.State != "ci_failed" {
				t.Errorf("got %d %+v", got.code, w)
			}
		})
	}
}

// Between two jobs, one of which needs the other, every check has passed.
func TestWaitMergeableDoesNotTrustCleanBetweenJobs(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	build := check("build", "completed", "success")
	api := waitAPI(t, clock,
		change{-time.Hour, both(headIs(newSHA), mergeable("clean"), ci(newSHA, "in_progress", build))},
		change{10 * time.Second, both(mergeable("unstable"), ci(newSHA, "completed", build, check("test", "completed", "failure")))},
	)

	if got, w := waitMergeable(t, clock, api, "7", "--timeout", "10m"); got.code != output.Unmet || w.State != "ci_failed" {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitMergeableTrustsCleanOnceChecksHadTimeToAppear(t *testing.T) {
	passed := ci(newSHA, "completed", check("test", "completed", "success"))
	tests := []struct {
		name    string
		world   change
		elapsed int
	}{
		{"no CI, just pushed", change{0, headIs(newSHA)}, 30},
		{"no CI, pushed 20 seconds ago", change{-20 * time.Second, headIs(newSHA)}, 10},
		{"no CI, pushed long ago", change{-time.Hour, headIs(newSHA)}, 0},
		{"passed, pushed long ago", change{-time.Hour, both(headIs(newSHA), passed)}, 0},
		{"just pushed, and the local clock is an hour ahead", change{0, both(headIs(newSHA), func(g *ciWorld) { g.skew = -time.Hour })}, 30},
		{"pushed long ago, and the local clock is an hour behind", change{-time.Hour, both(headIs(newSHA), func(g *ciWorld) { g.skew = time.Hour })}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{tt.world.at, both(tt.world.apply, mergeable("clean"))})

			if got, w := waitMergeable(t, clock, api, "7", "--timeout", "10m"); got.code != output.OK || w.State != "mergeable" || w.ElapsedSeconds != tt.elapsed {
				t.Errorf("got %d %q %+v, want 0 after %d seconds", got.code, got.stderr, w, tt.elapsed)
			}
		})
	}
}

// A comment moves updated_at too, so it may hold back clean, but not for
// longer than the checks need.
func TestWaitMergeableIsNotHeldBackByABusyPullRequest(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	changes := []change{{-time.Hour, both(headIs(newSHA), mergeable("clean"))}}
	for at := time.Duration(0); at < time.Minute; at += 5 * time.Second {
		changes = append(changes, change{at, func(g *ciWorld) { g.updated = at }})
	}

	if got, w := waitMergeable(t, clock, waitAPI(t, clock, changes...), "7", "--timeout", "10m"); got.code != output.OK || w.ElapsedSeconds != 30 {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitMergeableAfterAPushWaitsForTheNewHead(t *testing.T) {
	for _, args := range [][]string{nil, {"7"}} {
		for _, old := range []string{"clean", "dirty", "behind"} {
			t.Run(fmt.Sprint(args, old), func(t *testing.T) {
				pushed := pushedRepo(t)
				clock := &fakeClock{}
				api := waitAPI(t, clock,
					change{-time.Hour, both(headIs(oldSHA), mergeable(old), ci(oldSHA, "completed", check("test", "completed", "success")))},
					change{time.Second, both(headIs(pushed), mergeable("unstable"), ci(pushed, "in_progress", check("test", "in_progress", "")))},
					change{50 * time.Second, both(mergeable("clean"), ci(pushed, "completed", check("test", "completed", "success")))},
				)

				got, w := waitMergeable(t, clock, api, append(args, "--timeout", "10m")...)

				if got.code != output.OK || w.State != "mergeable" || w.HeadSHA != pushed || w.ElapsedSeconds != 60 {
					t.Errorf("got %d %q %+v", got.code, got.stderr, w)
				}
			})
		}
	}
}

// Only the branch itself tells of a push from another checkout.
func TestWaitMergeableAfterAPushFromElsewhereWaitsForTheNewHead(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{-time.Hour, both(headIs(oldSHA), mergeable("clean"), ci(oldSHA, "completed", check("test", "completed", "success")))},
		change{0, func(g *ciWorld) { g.pushed = newSHA }},
		change{time.Second, both(headIs(newSHA), mergeable("unstable"), ci(newSHA, "in_progress", check("test", "in_progress", "")))},
		change{50 * time.Second, both(mergeable("clean"), ci(newSHA, "completed", check("test", "completed", "success")))},
	)

	if got, w := waitMergeable(t, clock, api, "7", "--timeout", "10m"); got.code != output.OK || w.HeadSHA != newSHA || w.ElapsedSeconds != 60 {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

func TestWaitMergeableWhenTheBranchCannotBeRead(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		elapsed int
	}{
		// Such as that of a private fork.
		{"for good", http.StatusNotFound, 0},
		{"for now", http.StatusBadGateway, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{-time.Hour, both(headIs(newSHA), mergeable("clean"), func(g *ciWorld) {
					g.brokenPath = "/git/ref/heads/feat/x"
					g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tt.status) }
				})},
				change{5 * time.Second, func(g *ciWorld) { g.broken = nil }},
			)

			if got, w := waitMergeable(t, clock, api, "7", "--timeout", "10m"); got.code != output.OK || w.State != "mergeable" || w.ElapsedSeconds != tt.elapsed {
				t.Errorf("got %d %q %+v, want 0 after %d seconds", got.code, got.stderr, w, tt.elapsed)
			}
		})
	}
}

func TestWaitMergeableEndsWhenWaitingCannotHelp(t *testing.T) {
	failing := ci(newSHA, "in_progress", check("lint", "completed", "failure"), check("test", "in_progress", ""))
	tests := []struct {
		name  string
		world func(*ciWorld)
		state string
		says  string
	}{
		{"a conflict", mergeable("dirty"), "conflict", "main"},
		{"a failed check, though others run", both(mergeable("unstable"), failing), "ci_failed", "1 of 2 checks failed"},
		{"a failed required check", both(mergeable("blocked"), failing), "ci_failed", "1 of 2 checks failed"},
		{"a base that moved on", mergeable("behind"), "behind", "main"},
		{"pre-receive hooks", mergeable("has_hooks"), "has_hooks", "hooks"},
		// GitHub calls a draft clean when nothing else is in its way.
		{"a draft", both(mergeable("clean"), more(`,"draft":true`)), "draft", "draft"},
		{"a closed pull request", both(mergeable("clean"), more(`,"state":"closed"`)), "closed", "closed"},
		{"a merged pull request", both(mergeable("unknown"), more(`,"state":"closed","merged":true`)), "merged", "merged"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{-time.Hour, both(headIs(newSHA), tt.world)})

			got, w := waitMergeable(t, clock, api, "7", "--timeout", "10m")

			if got.code != output.Unmet || w.State != tt.state || w.HeadSHA != newSHA || w.ElapsedSeconds != 0 {
				t.Errorf("got %d %+v", got.code, w)
			}
			if e := jsonError(t, got.stderr); e["kind"] != tt.state || e["code"] != 9.0 || !strings.Contains(e["message"].(string), tt.says) {
				t.Errorf("error = %v", e)
			}
		})
	}
}

func TestWaitMergeableTimesOutWithTheStateSoFar(t *testing.T) {
	passed := ci(newSHA, "completed", check("test", "completed", "success"))
	for _, state := range []string{"blocked", "unknown", "unstable", "a state from the future"} {
		t.Run(state, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{-time.Hour, both(headIs(newSHA), mergeable(state), passed)})

			got, w := waitMergeable(t, clock, api, "7", "--timeout", "45s")

			want := waitedMergeable{Number: 7, State: "pending", MergeableState: state, HeadSHA: newSHA, ElapsedSeconds: 45, Checks: []checkRowJSON{{"test", "SUCCESS", "pass"}}}
			if got.code != output.Timeout || !reflect.DeepEqual(w, want) {
				t.Errorf("got %d\n%+v, want\n%+v", got.code, w, want)
			}
			if e := jsonError(t, got.stderr); e["kind"] != "timeout" || e["code"] != 124.0 {
				t.Errorf("error = %v", e)
			}
		})
	}
}

func TestWaitMergeableTimesOutBeforeItSawThePullRequest(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, func(g *ciWorld) {
		g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
	}})

	got, w := waitMergeable(t, clock, api, "7", "--timeout", "20s")

	if got.code != output.Timeout || w.State != "pending" || w.MergeableState != "unknown" || w.Checks == nil {
		t.Errorf("got %d %q", got.code, got.stdout)
	}
}

func TestWaitMergeableNeedsAUsableTimeout(t *testing.T) {
	for _, args := range [][]string{nil, {"--timeout", "0"}} {
		if got := run(t, opts{}, append([]string{"wait", "mergeable", "7"}, args...)...); got.code != output.Usage || !strings.Contains(got.stderr, "timeout") {
			t.Errorf("%v: got %d %q, want 2 naming timeout", args, got.code, got.stderr)
		}
	}
}

func TestWaitMergeableForAPerson(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), mergeable("clean"))},
				change{10 * time.Second, both(mergeable("unstable"), ci(newSHA, "in_progress", check("test", "in_progress", "")))},
				change{60 * time.Second, both(mergeable("clean"), ci(newSHA, "completed", check("test", "completed", "success")))},
			)

			got := run(t, opts{api: api.Server, clock: clock, errTerminal: terminal}, "wait", "mergeable", "7", "--timeout", "10m")

			want := ""
			if terminal {
				want = "2222222 clean\n2222222 unstable (1 pending)\n2222222 clean (1 pass)\n"
			}
			if got.code != output.OK || got.stderr != want {
				t.Errorf("got %d, stderr = %q, want %q", got.code, got.stderr, want)
			}
			if stdout := "state:\tmergeable\nmergeable_state:\tclean\nhead_sha:\t" + newSHA + "\nchecks:\t1 pass\n"; got.stdout != stdout {
				t.Errorf("stdout = %q, want %q", got.stdout, stdout)
			}
		})
	}
}
