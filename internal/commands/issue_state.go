package commands

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// closeReasons are gh's --reason values, by what the API calls them.
var closeReasons = map[string]string{"completed": "completed", "not planned": "not_planned", "duplicate": "duplicate"}

const stateHelp = " and print its URL. --comment is posted afterwards, also when the issue was %s already. " +
	"Each run posts it, as `ghm issue comment` does."

func newIssueClose(a *app) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "close {<number> | <url>}",
		Short: "Close an issue",
		Long:  "Close an issue" + fmt.Sprintf(stateHelp, "closed") + " Another --reason replaces that of a closed issue.",
		Example: "  ghm issue close 123\n" +
			"  ghm issue close 123 --reason \"not planned\" --comment \"See #100\"\n" +
			"  ghm issue close 123 --dry-run",
	}
	cmd.Flags().StringVarP(&reason, "reason", "r", "", "Reason for closing: {completed|not planned|duplicate}")
	return a.issueStateCommand(cmd, func() (string, string, error) {
		apiReason, ok := closeReasons[reason]
		if !ok && cmd.Flags().Changed("reason") {
			return "", "", output.UsageError(fmt.Sprintf("invalid --reason %q", reason), "use completed, \"not planned\" or duplicate")
		}
		return "closed", apiReason, nil
	})
}

func newIssueReopen(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "reopen {<number> | <url>}",
		Short:   "Reopen a closed issue",
		Long:    "Reopen a closed issue" + fmt.Sprintf(stateHelp, "open"),
		Example: "  ghm issue reopen 123\n  ghm issue reopen 123 --comment \"It is back in v2\"",
	}
	return a.issueStateCommand(cmd, func() (string, string, error) { return "open", "", nil })
}

// issueStateCommand makes cmd bring an issue to the state, for the reason, that
// wanted returns.
func (a *app) issueStateCommand(cmd *cobra.Command, wanted func() (state, reason string, err error)) *cobra.Command {
	var comment string
	cmd.Args = cobra.ExactArgs(1)
	cmd.Annotations = map[string]string{categoryKey: categoryRemoteWrite}
	out := output.BindObject(cmd, issueWriteFields)
	cmd.Flags().StringVarP(&comment, "comment", "c", "", "Leave a comment with this `text`")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		r, err := parseIssue(args[0])
		if err != nil {
			return err
		}
		state, reason, err := wanted()
		if err != nil {
			return err
		}
		if cmd.Flags().Changed("comment") && strings.TrimSpace(comment) == "" {
			return output.UsageError("the comment is empty", "pass some text with --comment")
		}
		i, err := a.setIssueState(cmd.Context(), r, state, reason, comment)
		if err != nil || a.dryRun {
			return err
		}
		if out.JSON() {
			return out.Print(a.io, i)
		}
		fmt.Fprintln(a.io.Out, i.URL)
		return nil
	}
	return cmd
}

// setIssueState changes the state before it comments. The other way round, a
// retry after a failure in between would comment twice.
func (a *app) setIssueState(ctx context.Context, r ref, state, reason, comment string) (issue, error) {
	base, c, err := a.baseClient(ctx, r.base)
	if err != nil {
		return issue{}, err
	}
	i, err := fetchIssue(ctx, c, base, r.number)
	if err != nil {
		return issue{}, err
	}
	a.log.Repo = base.String()
	a.logIssue(i)
	path := fmt.Sprintf("repos/%s/issues/%d", base, r.number)
	if !strings.EqualFold(i.State, state) || (reason != "" && !strings.EqualFold(i.StateReason, reason)) {
		fields := map[string]any{"state": state}
		if reason != "" {
			fields["state_reason"] = reason
		}
		var changed github.Issue
		if _, err := a.send(ctx, c, request{Method: http.MethodPatch, Path: path, Body: fields}, &changed); err != nil {
			return issue{}, err
		}
		if !a.dryRun {
			i = issueOf(&changed)
		}
	} else {
		fmt.Fprintf(a.io.Err, "issue #%d is %s already\n", r.number, state)
	}
	if comment != "" {
		if _, err := a.send(ctx, c, request{Method: http.MethodPost, Path: path + "/comments", Body: map[string]any{"body": comment}}, nil); err != nil {
			fmt.Fprintf(a.io.Err, "issue #%d is %s, but the comment failed\n", r.number, state)
			return issue{}, err
		}
	}
	return i, nil
}
