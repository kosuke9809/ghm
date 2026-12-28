package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

func newWait(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Wait for a pull request to get somewhere",
		Long: "Wait for a pull request to get somewhere.\n\n" +
			"A wait looks after 10 seconds, and then ever less often, up to every minute. With gh 2.105 or later installed " +
			"and logged in, it also hears from GitHub through `gh event listen`, and looks within seconds of a change.",
		Example: "  ghm wait ci --timeout 9m\n  ghm wait review --from copilot --timeout 9m\n  ghm wait mergeable --timeout 9m\n  ghm wait event --timeout 9m --json",
	}
	cmd.AddCommand(newWaitCI(a), newWaitReview(a), newWaitMergeable(a), newWaitEvent(a))
	return cmd
}

// Clock is the time that wait measures and sleeps by.
type Clock interface {
	Now() time.Time
	// Sleep returns early with ctx's error when ctx is done.
	Sleep(ctx context.Context, d time.Duration) error
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) Sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

const (
	// pollStep is the first interval, and how much each one adds to the last.
	pollStep    = 10 * time.Second
	maxInterval = time.Minute
	// requestTimeout is also how far a hanging request can take wait past
	// its --timeout.
	requestTimeout = 15 * time.Second
)

// lookFunc looks once at what is waited for, and says whether the wait is over,
// and if not, how soon to look again at the latest.
type lookFunc = func(context.Context) (done bool, again time.Duration, err error)

// listenFunc calls changed each time what is waited for may have changed, until
// ctx is done or timeout has passed. It returns early when it cannot tell.
type listenFunc = func(ctx context.Context, timeout time.Duration, changed func())

// poll calls look at growing intervals until it is done, fails for good, or
// timeout has passed, when it looks one last time. A look that is not done may
// ask to be called again sooner than the interval, after again. So may listen,
// unless it is nil.
func poll(ctx context.Context, clock Clock, timeout time.Duration, listen listenFunc, look lookFunc) error {
	return pollEvery(ctx, clock, 0, timeout, listen, look)
}

// pollEvery is poll with a fixed interval, unless that is 0, and without end
// when timeout is 0.
func pollEvery(ctx context.Context, clock Clock, interval, timeout time.Duration, listen listenFunc, look lookFunc) error {
	ctx, stop := context.WithCancel(ctx)
	var listening sync.WaitGroup
	defer func() {
		// What listens may be a process of its own, which must not outlive ghm.
		stop()
		listening.Wait()
	}()
	deadline := clock.Now().Add(timeout)
	var changed chan struct{}
	for growing := pollStep; ; {
		done, again, err := look(ctx)
		if done || (err != nil && !transient(err)) {
			return err
		}
		sleep := cmp.Or(interval, growing)
		if timeout > 0 {
			left := deadline.Sub(clock.Now())
			if left <= 0 {
				timedOut := &output.Error{Code: output.Timeout, Kind: "timeout", Message: fmt.Sprintf("timed out after %s", timeout),
					Hint: "run the same command again to keep waiting"}
				if err != nil {
					timedOut.Message += ": " + err.Error()
				}
				return timedOut
			}
			sleep = min(sleep, left)
		}
		if again > 0 {
			sleep = min(sleep, again)
		}
		if err == nil && listen != nil && changed == nil {
			changed = make(chan struct{}, 1)
			left := deadline.Sub(clock.Now())
			listening.Go(func() {
				listen(ctx, left, func() {
					select {
					case changed <- struct{}{}:
					default:
					}
				})
			})
		}
		woken, err := sleepUntil(ctx, clock, sleep, changed)
		if err != nil {
			return err
		}
		// A change says nothing about how long the rest will take.
		if !woken {
			growing = min(growing+pollStep, maxInterval)
		}
	}
}

// sleepUntil sleeps for d, or until changed says so.
func sleepUntil(ctx context.Context, clock Clock, d time.Duration, changed <-chan struct{}) (woken bool, err error) {
	asleep, wake := context.WithCancel(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-changed:
			woken = true
			wake()
		case <-asleep.Done():
		}
	}()
	err = clock.Sleep(asleep, d)
	wake()
	<-watched
	if woken {
		err = ctx.Err()
	}
	return woken, err
}

// waiter is one run of a wait command, with a result of type T.
type waiter[T any] interface {
	look(context.Context) (done bool, again time.Duration, err error)
	// result is what the last look saw.
	result() T
	// outcome is the error a finished wait ends with.
	outcome() error
}

func checkTimeout(timeout time.Duration) error {
	if timeout <= 0 {
		return output.UsageError(fmt.Sprintf("invalid --timeout %s", timeout), "use a duration of more than 0, such as 9m")
	}
	return nil
}

// poller is poll, or poll that also shows a person what it waits for.
type poller func(ctx context.Context, timeout time.Duration, look lookFunc) error

// runWait polls w and prints its result, also when timeout passes first.
func runWait[T any](ctx context.Context, a *app, out *output.Object[T], timeout time.Duration, w waiter[T], poll poller) error {
	if err := checkTimeout(timeout); err != nil {
		return err
	}
	err := poll(ctx, timeout, w.look)
	if err != nil && output.Classify(err).Code != output.Timeout {
		return err
	}
	if err := out.Print(a.io, w.result()); err != nil {
		return err
	}
	if err != nil {
		return err
	}
	return w.outcome()
}

// transient reports whether err, a network failure or a 5xx, may go away by
// itself.
func transient(err error) bool {
	if resp, ok := errors.AsType[*github.ErrorResponse](err); ok {
		return resp.Response.StatusCode >= http.StatusInternalServerError
	}
	_, ok := errors.AsType[net.Error](err)
	return ok
}

// getPages collects the items of every page of path.
func getPages[P, T any](ctx context.Context, api *ghclient.Conditional, path string, query url.Values, items func(P) []T) ([]T, error) {
	const perPage = 100
	var all []T
	for page := 1; ; page++ {
		q := url.Values{"per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
		maps.Copy(q, query)
		var p P
		if err := api.Get(ctx, path+"?"+q.Encode(), &p); err != nil {
			return nil, err
		}
		got := items(p)
		all = append(all, got...)
		if len(got) < perPage {
			return all, nil
		}
	}
}

// changesOf tells of the changes to t, once a look has found which pull request
// it is.
func (a *app) changesOf(t *prTarget) listenFunc {
	if a.cfg.Listen == nil {
		return nil
	}
	return func(ctx context.Context, timeout time.Duration, changed func()) {
		a.cfg.Listen(ctx, fmt.Sprintf("https://github.com/%s/pull/%d", t.base, t.number), timeout, changed)
	}
}
