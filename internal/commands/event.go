package commands

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kosuke9809/ghm/internal/output"
)

func newEvent(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "event",
		Short:   "Listen to the events of a pull request",
		Example: "  ghm event listen --resource https://github.com/octocat/hello/pull/123 --event com.github.pull_request.review.submitted.v1",
	}
	cmd.AddCommand(newEventListen(a))
	return cmd
}

func newEventListen(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "listen",
		Short: "Print a pull request's events, through gh",
		Long: "Run `gh event listen` with the same flags, and print what it prints: a line of JSON for each event. It ends " +
			"after the first event, unless --count or --follow says otherwise.\n\n" +
			"It needs gh 2.105 or later, and uses gh's login, not git's credential. GitHub's events are in preview, and it " +
			"refuses ghm's own requests for them.\n\n" +
			"An event names its kind and a URL, not what was said, and what happened before it listened is lost. " +
			"`ghm wait event` gives the text too, misses nothing between two runs, and works without gh.\n\n" +
			"The types are com.github.pull_request. and then review.submitted.v1, comment.created.v1, state.changed.v1, " +
			"head.changed.v1, merge_conflict.v1 or check_suite.status.changed.v1.\n\n" +
			"Exits 124 at --timeout, and 9 without a gh that can listen.",
		Example: "  ghm event listen --resource https://github.com/octocat/hello/pull/123 --event com.github.pull_request.review.submitted.v1 --timeout 9m\n" +
			"  ghm event listen --resource https://github.com/octocat/hello/pull/123 --event com.github.pull_request.comment.created.v1 --follow --jq .data.api_url",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	// gh checks the values.
	f := cmd.Flags()
	f.String("resource", "", "Listen to the pull request at this `url`")
	f.StringArray("event", nil, "Listen to events of this `type`; repeat it, or separate with commas")
	f.String("subscription", "", "Listen to the subscription with this `id` instead")
	f.String("count", "", "End after `n` events (default 1)")
	f.Bool("follow", false, "Go on until stopped")
	f.String("timeout", "", "Give up after this `duration`, such as 90s or 9m")
	f.StringP("jq", "q", "", "Filter each event with a jq `expression`")
	f.StringP("template", "t", "", "Format each event with a Go `template`")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		// An older gh does not know the command, and says so for its help too.
		if err := exec.CommandContext(ctx, "gh", "event", "listen", "--help").Run(); err != nil && ctx.Err() == nil {
			return &output.Error{Code: output.Unmet, Kind: "gh_required", Message: "there is no gh that has `gh event listen`",
				Hint: "install or update gh to 2.105 or later, or use `ghm wait event`, which works without it"}
		}
		gh := exec.CommandContext(ctx, "gh", append([]string{"event", "listen"}, given(cmd)...)...) //nolint:gosec // They are flags of gh's.
		gh.Stdout, gh.Stderr = a.io.Out, a.io.Err
		return a.ghEnded(ctx, gh.Run())
	}
	return cmd
}

// given are the flags that cmd was run with.
func given(cmd *cobra.Command) []string {
	var args []string
	cmd.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if !f.Changed || f.Name == "help" {
			return
		}
		values := []string{f.Value.String()}
		if many, ok := f.Value.(pflag.SliceValue); ok {
			values = many.GetSlice()
		}
		for _, v := range values {
			args = append(args, "--"+f.Name+"="+v)
		}
	})
	return args
}

// ghEnded is the error for how a gh that waited ended. gh has said itself what
// is wrong.
func (a *app) ghEnded(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errInterrupted
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return err
	}
	a.told = true
	switch exit.ExitCode() {
	case 4:
		return &output.Error{Code: output.Unauthorized, Kind: "unauthorized", Message: "gh is not logged in"}
	case 8:
		return &output.Error{Code: output.Timeout, Kind: "timeout", Message: "timed out"}
	}
	return &output.Error{Code: output.Unexpected, Kind: "unexpected", Message: "gh failed"}
}
