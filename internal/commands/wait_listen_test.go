package commands_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
)

func TestWaitLooksAsSoonAsThePullRequestChanges(t *testing.T) {
	const change1, unheard = 13 * time.Second, 30 * time.Second
	for name, c := range map[string]struct {
		hears         bool
		atLeast, less time.Duration
	}{
		"told of the change": {true, change1, unheard},
		// As without gh, it looks after 10 and 20 more seconds.
		"listening ends at once": {false, unheard, unheard + 10*time.Second},
	} {
		for _, args := range [][]string{{"wait", "ci"}, {"wait", "mergeable"}, {"wait", "review", "--from", "octocat"}} {
			t.Run(name+"/"+args[1], func(t *testing.T) {
				githubRepo(t)
				clock := &fakeClock{runs: true}
				api := waitAPI(t, clock,
					change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")), func(g *ciWorld) { g.review.users = map[string]string{"/users/octocat": `{"id":1,"login":"octocat"}`} })},
					change{change1, both(ci(newSHA, "completed", check("test", "completed", "failure")), func(g *ciWorld) {
						g.review.reviews = []submitted{{id: 1, by: person{id: 1, login: "octocat"}, state: "APPROVED", at: "2026-01-01T00:00:13Z"}}
					})},
				)
				type call struct {
					url     string
					timeout time.Duration
				}
				calls := make(chan call, 9)
				var ended atomic.Bool
				listen := func(ctx context.Context, url string, timeout time.Duration, changed func()) {
					defer ended.Store(true)
					calls <- call{url, timeout}
					if !c.hears {
						return
					}
					for clock.elapsed() < change1 && ctx.Err() == nil {
						time.Sleep(time.Millisecond)
					}
					changed()
					<-ctx.Done()
					// It takes a while to end gh.
					time.Sleep(50 * time.Millisecond)
				}

				began := clock.elapsed()
				got := run(t, opts{api: api.Server, clock: clock, listen: listen}, append(args, "7", "--timeout", "9m", "--json", "state")...)

				if took := clock.elapsed() - began; took < c.atLeast || took >= c.less {
					t.Errorf("took %s, want %s to %s", took, c.atLeast, c.less)
				}
				if got.code == output.Timeout || got.stdout == "" {
					t.Errorf("got %d %s %s", got.code, got.stdout, got.stderr)
				}
				if !ended.Load() {
					t.Error("the wait ended before what listens did")
				}
				if len(calls) != 1 {
					t.Fatalf("listened %d times, want once", len(calls))
				}
				if l := <-calls; l.url != "https://github.com/o/r/pull/7" || l.timeout <= 0 || l.timeout > 9*time.Minute {
					t.Errorf("listened to %+v", l)
				}
			})
		}
	}
}

func TestWaitDoesNotListenWhenTheFirstLookEndsIt(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "failure")))})
	listen := func(context.Context, string, time.Duration, func()) { t.Error("listened") }

	if got := run(t, opts{api: api.Server, clock: clock, listen: listen}, "wait", "ci", "7", "--timeout", "9m"); got.code != output.CIFailed {
		t.Errorf("got %d %s", got.code, got.stderr)
	}
}
