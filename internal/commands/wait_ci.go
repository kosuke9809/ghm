package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/live"
	"github.com/kosuke9809/ghm/internal/output"
)

// checkList prints for a person as its summary, and in JSON as the rows of
// ci status.
type checkList []ciCheck

func (l checkList) String() string { return summary(l) }

func (l checkList) MarshalJSON() ([]byte, error) {
	rows := make([]map[string]any, len(l))
	for i, c := range l {
		rows[i] = map[string]any{}
		for _, f := range ciCheckFields {
			rows[i][f.Name] = f.Get(c)
		}
	}
	return json.Marshal(rows)
}

type waitCIResult struct {
	number   int
	head     string
	state    ciState
	checks   checkList
	noChecks bool
	elapsed  time.Duration
}

var waitCIFields = tableOf([]output.Field[waitCIResult]{
	{Name: "number", Get: func(r waitCIResult) any { return r.number }},
	{Name: "state", Get: func(r waitCIResult) any { return r.state }},
	{Name: "head_sha", Get: func(r waitCIResult) any { return r.head }},
	{Name: "checks", Get: func(r waitCIResult) any { return r.checks }},
	{Name: "no_checks", Get: func(r waitCIResult) any { return r.noChecks }},
	{Name: "elapsed_seconds", Get: func(r waitCIResult) any { return int(r.elapsed.Seconds()) }},
}, "state", "head_sha", "checks")

func newWaitCI(a *app) *cobra.Command {
	var timeout, grace time.Duration
	var required bool
	cmd := &cobra.Command{
		Use:   "ci [<number> | <url> | <branch>] --timeout <duration>",
		Short: "Wait for the CI checks of a pull request to finish",
		Long: "Wait until the checks of a pull request's head commit have finished, and say how they ended. Without an " +
			"argument, use the pull request whose head is the current branch. A push while waiting moves the wait to " +
			"the new head commit.\n\n" +
			"Exits 0 when every check passed or was skipped, or no check appeared within --grace (no_checks is true " +
			"then); 8 as soon as one failed or was cancelled; 9 when the pull request has conflicts, for which GitHub " +
			"starts no CI; and 124 at --timeout.\n\n" +
			"After a push, checks appear one by one over some seconds. So a pass counts only --grace after the pull " +
			"request last changed, or after the wait first saw its head commit, whichever is earlier. Until then the " +
			"state is pending. A failure needs no such time. Neither counts while the pull request's branch has a newer " +
			"commit than its head.",
		Example: "  ghm wait ci --timeout 9m\n" +
			"  ghm wait ci 123 --timeout 9m --required\n" +
			"  ghm wait ci my-branch --timeout 90s --json state,head_sha,checks\n" +
			"  ghm wait ci --timeout 9m --json checks --jq '.checks[] | select(.bucket == \"fail\") | .link'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, waitCIFields)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Give up after this `duration`, such as 90s or 9m (required)")
	cmd.Flags().DurationVar(&grace, "grace", checkGrace, "How long to give checks to appear before trusting a pass, or that there are none")
	cmd.Flags().BoolVar(&required, "required", false, "Only judge the checks that branch protection requires")
	_ = cmd.MarkFlagRequired("timeout")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if grace < 0 {
			return output.UsageError(fmt.Sprintf("invalid --grace %s", grace), "use a duration of 0 or more, such as 30s")
		}
		w := &ciWait{headWatch: a.watchHead(optionalArg(args), grace)}
		w.requiredOnly = required
		listen := a.changesOf(&w.target)
		if a.io.ErrSize == nil {
			return runWait(cmd.Context(), a, out, timeout, w, func(ctx context.Context, timeout time.Duration, look lookFunc) error {
				return poll(ctx, a.cfg.Clock, timeout, listen, look)
			})
		}
		var reasons map[string]live.Reason
		onScreen := func(ctx context.Context, timeout time.Duration, _ lookFunc) (err error) {
			s := live.Screen{Out: output.Raw(a.io.Err), Color: a.io.ErrColor, Now: a.cfg.Clock.Now, Deadline: a.cfg.Clock.Now().Add(timeout)}
			// A person who looks on should not learn of a failure a minute late.
			reasons, err = a.pollLive(ctx, s, pollStep, timeout, listen, w)
			return err
		}
		if !a.io.Terminal || out.JSON() {
			return runWait(cmd.Context(), a, out, timeout, w, onScreen)
		}
		if err := checkTimeout(timeout); err != nil {
			return err
		}
		err := onScreen(cmd.Context(), timeout, w.look)
		return a.tell(w, reasons, err, a.waysOfPR(cmd, args, w.target.number))
	}
	return cmd
}

// ciWait is one run of wait ci.
type ciWait struct {
	headWatch
	// trusted is set once the state of the checks is good to end on.
	trusted bool
}

func (w *ciWait) look(ctx context.Context) (done bool, again time.Duration, err error) {
	if err := w.refresh(ctx); err != nil {
		return false, 0, err
	}
	switch w.seen.ciState() {
	case ciFailed:
		// The failure may be that of the commit before a push.
		w.trusted, again, err = w.settled(ctx, 0)
	case ciPassed:
		w.trusted, again, err = w.settled(ctx, w.checksDue())
	case ciNone:
		w.trusted, again, err = w.settled(ctx, w.giveUp.Sub(w.cfg.Clock.Now()))
	}
	state := w.state()
	w.progress(string(state))
	return w.trusted || state == ciConflict, again, err
}

// state is what the checks add up to. A pass or a failure that may not
// last is pending.
func (w *ciWait) state() ciState {
	state := w.seen.ciState()
	if (state == ciPassed || state == ciFailed) && !w.trusted {
		return ciPending
	}
	return state
}

func (w *ciWait) result() waitCIResult {
	return waitCIResult{number: w.target.number, head: w.head, state: w.state(), checks: w.seen.checks, noChecks: w.trusted && w.state() == ciNone, elapsed: w.elapsed()}
}

func (w *ciWait) outcome() error { return w.ciOutcome() }

// ciOutcome is the error that waiting for the checks of w's head ends with.
func (w *headWatch) ciOutcome() error {
	if w.seen.ciState() == ciConflict {
		return w.conflict(", and GitHub starts no CI until they are resolved")
	}
	return ciOutcome(w.seen.checks)
}
