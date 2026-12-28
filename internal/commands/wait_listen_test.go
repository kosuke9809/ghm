package commands_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/commands"
	"github.com/kosuke9809/ghm/internal/output"
)

// wokenClock is asleep until something wakes the sleeper, when it is at.
type wokenClock struct {
	*fakeClock
	at     time.Duration
	asleep chan struct{}
}

func (c wokenClock) Sleep(ctx context.Context, _ time.Duration) error {
	c.mu.Lock()
	c.passed = c.at
	c.mu.Unlock()
	c.asleep <- struct{}{}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(20 * time.Second):
		return errors.New("nothing woke the wait")
	}
}

func TestWaitLooksAsSoonAsThePullRequestChanges(t *testing.T) {
	const changes = 13 * time.Second
	for name, c := range map[string]struct {
		hears bool
		want  time.Duration
	}{
		"told of the change": {true, changes},
		// As without gh, it looks after 10 and 20 more seconds.
		"listening ends at once": {false, 30 * time.Second},
	} {
		for _, args := range [][]string{{"wait", "ci"}, {"wait", "mergeable"}, {"wait", "review", "--from", "octocat"}} {
			t.Run(name+"/"+args[1], func(t *testing.T) {
				githubRepo(t)
				passing := &fakeClock{}
				api := waitAPI(t, passing,
					change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")), func(g *ciWorld) { g.review.users = map[string]string{"/users/octocat": `{"id":1,"login":"octocat"}`} })},
					change{changes, both(ci(newSHA, "completed", check("test", "completed", "failure")), func(g *ciWorld) {
						g.review.reviews = []submitted{{id: 1, by: person{id: 1, login: "octocat"}, state: "APPROVED", at: "2026-01-01T00:00:13Z"}}
					})},
				)
				var clock commands.Clock = passing
				asleep := make(chan struct{}, 9)
				if c.hears {
					clock = wokenClock{passing, changes, asleep}
				}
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
					<-asleep
					changed()
					<-ctx.Done()
					// It takes a while to end gh.
					time.Sleep(50 * time.Millisecond)
				}

				got := run(t, opts{api: api.Server, clock: clock, listen: listen}, append(args, "7", "--timeout", "9m", "--json", "state")...)

				if took := passing.elapsed(); took != c.want {
					t.Errorf("took %s, want %s", took, c.want)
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
				if l := <-calls; l != (call{"https://github.com/o/r/pull/7", 9 * time.Minute}) {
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
