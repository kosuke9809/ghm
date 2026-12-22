package commands

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// watchFlags say which checks of a pull request to watch, and how.
type watchFlags struct {
	// interval is in seconds, as in gh.
	interval           int
	failFast, required bool
}

func (f *watchFlags) bind(cmd *cobra.Command) {
	bindInterval(cmd, &f.interval, 10)
	cmd.Flags().BoolVar(&f.failFast, "fail-fast", false, "Stop watching at the first failed check")
	cmd.Flags().BoolVar(&f.required, "required", false, "Only show the checks that branch protection requires")
}

func bindInterval(cmd *cobra.Command, interval *int, seconds int) {
	cmd.Flags().IntVarP(interval, "interval", "i", seconds, "Look at the checks every this many `seconds` while watching")
}

const watchHelp = "At a terminal, the checks are redrawn in place, and their last state stays on the screen. Otherwise, each check whose " +
	"state changed adds a line to stderr, and stdout gets only the last state. With --json, those lines are left out unless stderr is a terminal.\n\n"

func newCIWatch(a *app) *cobra.Command {
	var flags watchFlags
	cmd := &cobra.Command{
		Use:   "watch [<number> | <url> | <branch>]",
		Short: "Show the CI checks of a pull request until they have all finished",
		Long: "Show the checks of a pull request's head commit until they have all finished, or with --fail-fast, until one has failed. " +
			"A push while watching moves the watch to the new head commit. Without an argument, use the pull request whose head is the " +
			"current branch. `ghm pr checks --watch` is the same command.\n\n" + watchHelp +
			"After a push, checks appear one by one over some seconds, so the watch ends only 30 seconds after the pull request last " +
			"changed, as `ghm wait ci` does for a pass. It has no time limit: an agent should use `ghm wait ci --timeout` instead, which also " +
			"ends at the first failure.\n\n" +
			"Exits 0 when every check passed or was skipped, or there are none; 8 when any failed or was cancelled; and 9 when the " +
			"pull request has conflicts, for which GitHub starts no CI.",
		Example: "  ghm ci watch\n" +
			"  ghm ci watch 123 --fail-fast\n" +
			"  ghm ci watch my-branch --required --interval 30\n" +
			"  ghm ci watch 123 --json name,bucket",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, ciCheckTable)
	flags.bind(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return a.watchPR(cmd.Context(), out, optionalArg(args), flags)
	}
	return cmd
}

func newRunWatch(a *app) *cobra.Command {
	var interval int
	cmd := &cobra.Command{
		Use:   "watch [<run-id>]",
		Short: "Show the jobs of a GitHub Actions run until it has finished",
		Long: "Show the jobs of a GitHub Actions run until the run has finished. Without a run ID, this is `ghm ci watch` for the pull " +
			"request whose head is the current branch.\n\n" + watchHelp +
			"Exits 0 when the run succeeded or was skipped, and 8 when it failed or was cancelled.",
		Example: "  ghm run watch 12345\n" +
			"  ghm run watch 12345 --interval 10 --json name,bucket",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, ciCheckTable)
	bindInterval(cmd, &interval, 3)
	cmd.Flags().Bool("exit-status", true, "Accepted as in gh; the exit code always says how the run ended")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		if len(args) == 0 {
			return a.watchPR(ctx, out, "", watchFlags{interval: interval})
		}
		r, err := a.workflowRun(ctx, args[0])
		if err != nil {
			return err
		}
		return a.watch(ctx, out, interval, &r)
	}
	return cmd
}

func (a *app) watchPR(ctx context.Context, out *output.List[ciCheck], arg string, flags watchFlags) error {
	w := &prWatch{headWatch: a.watchHead(arg, checkGrace), failFast: flags.failFast}
	w.requiredOnly = flags.required
	return a.watch(ctx, out, flags.interval, w)
}

// watched is something whose checks watch shows.
type watched interface {
	look(context.Context) (done bool, again time.Duration, err error)
	// view is what the last look saw.
	view() watchView
	// outcome is the error a finished watch ends with.
	outcome() error
}

type watchView struct {
	title, sha string
	checks     []ciCheck
}

var errInterrupted = &output.Error{Code: output.Unexpected, Kind: "interrupted", Message: "interrupted"}

// watchPatience is how long GitHub may fail to answer before watch gives up.
const watchPatience = 5 * time.Minute

// watch shows w's checks every interval seconds until they are done.
func (a *app) watch(ctx context.Context, out *output.List[ciCheck], interval int, w watched) error {
	if interval < 1 {
		return output.UsageError(fmt.Sprintf("invalid --interval %d", interval), "use a number of seconds of 1 or more")
	}
	out.Empty = "No checks"
	s := &watchScreen{io: a.io, out: out, interval: interval, live: a.io.Terminal && !out.JSON()}
	if s.live {
		// Ctrl+C has to give back the screen before it ends ghm.
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		fmt.Fprint(output.Raw(a.io.Out), enterScreen)
	}
	answered := a.cfg.Clock.Now()
	err := pollEvery(ctx, a.cfg.Clock, time.Duration(interval)*time.Second, 0, func(ctx context.Context) (bool, time.Duration, error) {
		done, again, err := w.look(ctx)
		now := a.cfg.Clock.Now()
		if err != nil {
			s.trouble(w.view(), err)
			return now.Sub(answered) >= watchPatience, 0, err
		}
		answered = now
		s.show(w.view(), done)
		return done, again, nil
	})
	if s.live {
		fmt.Fprint(output.Raw(a.io.Out), leaveScreen)
	}
	if ctx.Err() != nil {
		return errInterrupted
	}
	if err != nil {
		return err
	}
	if err := out.Print(a.io, w.view().checks); err != nil {
		return err
	}
	return w.outcome()
}

// The alternate screen leaves what the terminal showed before as it was.
const (
	enterScreen = "\x1b[?1049h"
	clearScreen = "\x1b[H\x1b[J"
	leaveScreen = "\x1b[?1049l"
)

// watchScreen shows checks while they run. When it is live it redraws them at
// the terminal, and otherwise it writes what changed to stderr.
type watchScreen struct {
	io       output.IO
	out      *output.List[ciCheck]
	interval int
	live     bool

	// last is the bucket of each check on stderr, for the commit sha. A check is
	// known by its name and link: its workflow can be missing at first.
	sha  string
	last map[ciCheck]string
	// failing is set while GitHub does not answer.
	failing bool
}

func (s *watchScreen) show(v watchView, done bool) {
	s.failing = false
	if s.live {
		note := ""
		if !done && countBuckets(v.checks)["pending"] == 0 {
			note = "Waiting for checks that may still appear."
		}
		s.draw(v, note)
		return
	}
	if s.out.JSON() && !s.io.ErrTerminal {
		return
	}
	if v.sha != s.sha {
		s.sha, s.last = v.sha, map[ciCheck]string{}
	}
	for _, c := range v.checks {
		key := ciCheck{Name: c.Name, Link: c.Link}
		if s.last[key] == c.Bucket {
			continue
		}
		s.last[key] = c.Bucket
		fmt.Fprintf(s.io.Err, "%.7s %s %s\n", v.sha, c.Bucket, c.fullName())
	}
}

// trouble shows that looking failed with err, which may go away.
func (s *watchScreen) trouble(v watchView, err error) {
	note := output.Text(err) + "; trying again"
	switch {
	case s.live:
		s.draw(v, note)
	case !s.failing && transient(err) && (!s.out.JSON() || s.io.ErrTerminal):
		fmt.Fprintln(s.io.Err, note)
	}
	s.failing = true
}

func (s *watchScreen) draw(v watchView, note string) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %.7s: %s\nLooking again every %d seconds. Press Ctrl+C to stop.\n%s\n\n", v.title, v.sha, summary(v.checks), s.interval, note)
	table, screen := s.io, output.Raw(s.io.Out)
	head := output.Visible(b.String())
	b.Reset()
	table.Out = &b
	_ = s.out.Print(table, v.checks)
	_, _ = io.WriteString(screen, clearScreen+head+b.String())
}

// prWatch is one run of ci watch.
type prWatch struct {
	headWatch
	failFast bool
}

// look is done when no check runs any more and another one is not to be
// expected, by the rule that wait ci trusts a pass by.
func (w *prWatch) look(ctx context.Context) (done bool, again time.Duration, err error) {
	if err := w.refresh(ctx); err != nil {
		return false, 0, err
	}
	switch state := w.seen.ciState(); {
	case state == ciConflict:
		return true, 0, nil
	case state == ciFailed && w.failFast:
		// The failure may be that of the commit before a push.
		return w.settled(ctx, 0)
	case w.seen.running, countBuckets(w.seen.checks)["pending"] > 0:
		return false, 0, nil
	case state == ciNone:
		return w.settled(ctx, w.giveUp.Sub(w.cfg.Clock.Now()))
	}
	return w.settled(ctx, w.checksDue())
}

func (w *prWatch) view() watchView {
	return watchView{fmt.Sprintf("#%d", w.target.number), w.head, w.seen.checks}
}

func (w *prWatch) outcome() error { return w.ciOutcome() }

func (r *workflowRun) look(ctx context.Context) (done bool, again time.Duration, err error) {
	err = r.read(ctx)
	return err == nil && r.GetStatus() == "completed", 0, err
}

func (r *workflowRun) view() watchView {
	return watchView{fmt.Sprintf("run %d", r.GetID()), r.GetHeadSHA(), r.checks()}
}

// outcome goes by the run's own conclusion, since a workflow can let a job fail.
func (r *workflowRun) outcome() error {
	if b := buckets[strings.ToUpper(r.GetConclusion())]; b == "pass" || b == "skipping" {
		return nil
	}
	return ciOutcome(r.checks())
}
