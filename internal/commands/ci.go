package commands

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

func newCI(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "ci",
		Short:   "Work with CI checks",
		Example: "  ghm ci status\n  ghm ci status 123 --required\n  ghm ci watch\n  ghm ci logs\n  ghm ci rerun",
	}
	cmd.AddCommand(newCIStatus(a, "status"), newCIWatch(a), newCILogs(a), newCIRerun(a))
	return cmd
}

var ciCheckFields = []output.Field[ciCheck]{
	{Name: "name", Get: func(c ciCheck) any { return c.Name }},
	{Name: "state", Get: func(c ciCheck) any { return c.State }},
	{Name: "bucket", Get: func(c ciCheck) any { return c.Bucket }},
	{Name: "link", Spare: true, Get: func(c ciCheck) any { return c.Link }},
	{Name: "workflow", Get: func(c ciCheck) any { return c.Workflow }},
	{Name: "description", Get: func(c ciCheck) any { return c.Description }},
	{Name: "startedAt", Get: func(c ciCheck) any { return c.StartedAt }},
	{Name: "completedAt", Get: func(c ciCheck) any { return c.CompletedAt }},
	{Name: "event", Get: func(c ciCheck) any { return c.Event }},
}

var ciCheckTable = tableOf(ciCheckFields, "name", "bucket", "workflow", "link")

const ciStatusQuery = `query($owner:String!,$repo:String!,$number:Int!,$first:Int!,$after:String){` +
	`repository(owner:$owner,name:$repo){pullRequest(number:$number){commits(last:1){nodes{commit{oid statusCheckRollup{` +
	`contexts(first:$first,after:$after){nodes{` + checkContextFields + `} ` + pageInfoFields + `}}}}}}}}`

// newCIStatus is ghm ci status, and under the name use, its alias ghm pr
// checks.
func newCIStatus(a *app, use string) *cobra.Command {
	var watch bool
	var flags watchFlags
	cmd := &cobra.Command{
		Use:   use + " [<number> | <url> | <branch>]",
		Short: "Show the CI checks of a pull request",
		Long: "Show the check runs and commit statuses of a pull request's head commit, keeping only the latest run of " +
			"each check. Without an argument, use the pull request whose head is the current branch. " +
			"ghm ci status and ghm pr checks are the same command.\n\n" +
			"Exits 0 when every check passed or was skipped, or there are none; 8 when any failed or was cancelled; " +
			"and otherwise 10 while any is still pending.\n\n" +
			"With --watch, this is `ghm ci watch`: it shows the checks until they have all finished.",
		Example: "  ghm ci status\n" +
			"  ghm ci status 123 --required\n" +
			"  ghm pr checks my-branch\n" +
			"  ghm pr checks --watch --fail-fast\n" +
			"  ghm ci status --json name,bucket,link --jq '.[] | select(.bucket == \"fail\")'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, ciCheckTable)
	cmd.Flags().BoolVar(&watch, "watch", false, "Show the checks until they have all finished")
	flags.bind(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		if watch {
			return a.watchPR(ctx, out, optionalArg(args), flags)
		}
		for _, name := range []string{"interval", "fail-fast"} {
			if cmd.Flags().Changed(name) {
				return output.UsageError(fmt.Sprintf("--%s requires --watch", name), "add --watch")
			}
		}
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		contexts, err := t.checkContexts(ctx)
		if err != nil {
			return err
		}
		rows := ciChecks(contexts, flags.required)
		out.Empty = fmt.Sprintf("No checks on #%d", t.number)
		if flags.required {
			out.Empty = fmt.Sprintf("No required checks on #%d", t.number)
		}
		if err := out.Print(a.io, rows); err != nil {
			return err
		}
		return ciOutcome(rows)
	}
	return cmd
}

// checkContexts are all the checks of t's head commit.
func (t prTarget) checkContexts(ctx context.Context) ([]checkContext, error) {
	_, contexts, err := t.headChecks(ctx)
	return contexts, err
}

// headChecks are t's head commit and all its checks.
func (t prTarget) headChecks(ctx context.Context) (sha string, contexts []checkContext, err error) {
	contexts, err = paginate(0, func(first int, after *string) (connection[checkContext], error) {
		vars := t.vars()
		vars["first"], vars["after"] = first, after
		var data struct {
			Repository struct{ PullRequest pullRequest }
		}
		err := ghclient.GraphQL(ctx, t.client, ciStatusQuery, vars, &data)
		if commits := data.Repository.PullRequest.Commits.Nodes; len(commits) > 0 {
			sha = commits[0].Commit.Oid
			return commits[0].Commit.StatusCheckRollup.Contexts, err
		}
		return connection[checkContext]{}, err
	})
	return sha, contexts, err
}

func ciOutcome(rows []ciCheck) error {
	counts := countBuckets(rows)
	switch stateOf(rows) {
	case ciFailed:
		return &output.Error{Code: output.CIFailed, Kind: "ci_failed",
			Message: fmt.Sprintf("%d of %d checks failed", counts["fail"]+counts["cancel"], len(rows))}
	case ciPending:
		return &output.Error{Code: output.Pending, Kind: "pending", Message: fmt.Sprintf("%d of %d checks are still pending", counts["pending"], len(rows)),
			Hint: "use `ghm wait ci` to wait"}
	}
	return nil
}
