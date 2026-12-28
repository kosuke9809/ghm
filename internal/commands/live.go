package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kosuke9809/ghm/internal/live"
	"github.com/kosuke9809/ghm/internal/output"
)

// watchedCommit is what a person looks at the checks of.
type watchedCommit interface {
	look(context.Context) (done bool, again time.Duration, err error)
	// commit is what the last look saw, and who can read more of it.
	commit() (live.Commit, *github.Client)
	// outcome is the error a finished watch ends with.
	outcome() error
}

var liveStates = map[string]live.State{"fail": live.Failed, "cancel": live.Cancelled, "pass": live.Passed, "skipping": live.Skipped}

func liveCommit(subject, sha string, checks []ciCheck) live.Commit {
	c := live.Commit{Subject: subject, SHA: sha}
	for _, check := range checks {
		state, finished := liveStates[check.Bucket]
		switch {
		case finished:
		case check.State == "IN_PROGRESS" || check.State == "PENDING":
			state = live.Running
		default:
			state = live.Queued
		}
		c.Checks = append(c.Checks, live.Check{Workflow: check.Workflow, Name: check.Name, Link: check.Link, State: state, Started: check.StartedAt, Ended: check.CompletedAt})
	}
	return c
}

func (w *headWatch) commit() (live.Commit, *github.Client) {
	if w.head == "" {
		return live.Commit{}, nil
	}
	return liveCommit(fmt.Sprintf("#%d", w.target.number), w.head, w.seen.checks), w.target.client
}

const (
	// told is how many failed checks a person is told the reason of at the end,
	// and toldLines how much of each log. ci logs has the rest.
	told      = 3
	toldLines = 10
)

// pollLive is pollEvery that shows on s what w looks like meanwhile. It also
// reads why checks failed, by their link, while s is still there to say so.
func (a *app) pollLive(ctx context.Context, s live.Screen, interval, timeout time.Duration, listen listenFunc, w watchedCommit) (map[string]live.Reason, error) {
	reasons := map[string]live.Reason{}
	err := s.Run(ctx, func(ctx context.Context, show func(live.Look)) error {
		var sha, before string
		err := pollEvery(ctx, a.cfg.Clock, interval, timeout, listen, func(ctx context.Context) (bool, time.Duration, error) {
			done, again, err := w.look(ctx)
			if err != nil {
				show(live.Look{Trouble: noAnswer(err)})
				return done, again, err
			}
			commit, _ := w.commit()
			if commit.SHA != sha {
				sha, before = commit.SHA, sha
			}
			show(live.Look{Commit: commit, Before: before, Settling: !done && len(commit.Checks) > 0 && commit.Finished()})
			return done, again, nil
		})
		commit, client := w.commit()
		for _, c := range commit.Checks {
			if err == nil && len(reasons) < told && (c.State == live.Failed || c.State == live.Cancelled) {
				reasons[c.Link] = a.reason(ctx, client, c, toldLines)
			}
		}
		return err
	})
	if errors.Is(err, live.ErrInterrupted) {
		err = errInterrupted
	}
	return reasons, err
}

func (a *app) reason(ctx context.Context, client *github.Client, c live.Check, lines int) live.Reason {
	f, err := a.readFailure(ctx, client, ciCheck{Name: c.Name, Link: c.Link}, lines)
	r := live.Reason{Steps: f.steps, Log: f.log, Note: strings.Replace(f.note, "details_url", c.Link, 1)}
	if err != nil {
		r.Note = "The log cannot be read: " + output.Text(err)
	}
	return r
}

// noAnswer is why err kept GitHub from answering, without the request.
func noAnswer(err error) string {
	if refused, ok := errors.AsType[*github.ErrorResponse](err); ok {
		return refused.Response.Status
	}
	if failed, ok := errors.AsType[*url.Error](err); ok {
		return failed.Err.Error()
	}
	return output.Text(err)
}

// ways are the commands to go on with, once checks were looked at.
type ways struct{ again, logs, rerun string }

// waysOfPR are those for the pull request that cmd was run with args for.
func (a *app) waysOfPR(cmd *cobra.Command, args []string, number int) ways {
	pr := cmp.Or(optionalArg(args), fmt.Sprint(number))
	if a.repo != "" {
		pr += " --repo " + a.repo
	}
	return ways{sameCommand(cmd, args), "ghm ci logs " + pr, "ghm ci rerun " + pr}
}

// sameCommand is the command line that cmd was run with.
func sameCommand(cmd *cobra.Command, args []string) string {
	line := append([]string{cmd.CommandPath()}, args...)
	cmd.Flags().Visit(func(f *pflag.Flag) {
		line = append(line, "--"+f.Name)
		switch f.Value.Type() {
		case "bool":
		case "duration":
			d := f.Value.String()
			for _, zero := range []string{"m0s", "h0m"} {
				if strings.HasSuffix(d, zero) {
					d = d[:len(d)-2]
				}
			}
			line = append(line, d)
		default:
			line = append(line, f.Value.String())
		}
	})
	return strings.Join(line, " ")
}

// tell leaves on the terminal what became of w's checks, and why, and returns
// the error to exit with: ended, or else that of the outcome.
func (a *app) tell(w watchedCommit, reasons map[string]live.Reason, ended error, next ways) error {
	commit, _ := w.commit()
	r := live.Result{Commit: commit, Reasons: reasons}
	if ended != nil {
		switch {
		case errors.Is(ended, errInterrupted):
			r.End = live.Interrupted
		case output.Classify(ended).Code == output.Timeout:
			r.End = live.TimedOut
		default:
			return ended
		}
	}
	err := ended
	if err == nil {
		err = w.outcome()
		if err != nil && output.Classify(err).Code != output.CIFailed {
			return err
		}
		r.Passed = err == nil
	}
	switch {
	case r.Passed:
	case !commit.Failed():
		r.Next = []live.Step{{Command: next.again, Purpose: "Keep waiting"}}
	default:
		r.Next = []live.Step{{Command: next.logs, Purpose: "Show more of the log"}}
		if commit.Finished() {
			r.Next = append(r.Next, live.Step{Command: next.rerun, Purpose: "Run the failed checks again"})
		}
	}
	a.told = true
	if _, err := io.WriteString(output.Raw(a.io.Out), r.Lines(a.cfg.Clock.Now(), a.io.Color)); err != nil {
		return err
	}
	return err
}
