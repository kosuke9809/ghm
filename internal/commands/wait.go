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
			"A wait looks after 10 seconds, and then ever less often, up to every minute.",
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

// poll calls look at growing intervals until it is done, fails for good, or
// timeout has passed, when it looks one last time. A look that is not done may
// ask to be called again sooner than the interval, after again.
func poll(ctx context.Context, clock Clock, timeout time.Duration, look lookFunc) error {
	return pollEvery(ctx, clock, 0, timeout, look)
}

// pollEvery is poll with a fixed interval, unless that is 0, and without end
// when timeout is 0.
func pollEvery(ctx context.Context, clock Clock, interval, timeout time.Duration, look lookFunc) error {
	deadline := clock.Now().Add(timeout)
	for growing := pollStep; ; growing = min(growing+pollStep, maxInterval) {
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
		if err := clock.Sleep(ctx, sleep); err != nil {
			return err
		}
	}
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
