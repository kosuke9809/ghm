package commands

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

// stackMergeFields are those of pr merge without the branches, which stack
// merge leaves alone.
var stackMergeFields = slices.DeleteFunc(slices.Clone(prMergeFields), func(f output.Field[mergeResult]) bool {
	return f.Name == "deleted_branches" || f.Name == "switched_to"
})

// newStackMerge is gh stack merge, from what GitHub knows: pr merge of a pull
// request in a GitHub stack, which merges the open ones below it too.
func newStackMerge(a *app) *cobra.Command {
	var f prMergeFlags
	var method string
	cmd := &cobra.Command{
		Use:   "merge {<number> | <url> | <branch>}",
		Short: "Merge a stack up to a pull request",
		Long: "Merge the open pull requests of a GitHub stack, from the lowest up to the one you name, into the stack's base " +
			"branch: all of them, or none when one cannot merge. A number names a pull request, or else a stack, which then " +
			"merges up to its top. A pull request that is in no stack exits 5; merge that with `ghm pr merge`.\n\n" +
			"Without --merge, --squash, --rebase or --merge-method, ask at the terminal which of the repository's methods to " +
			"use, and without a terminal exit 2. When the base branch has a merge queue, the pull requests go there instead " +
			"(state queued), and the queue picks the method. A failed check that the base branch does not require does not " +
			"stop the merge, and is in warnings.\n\n" +
			"GitHub merges in the background, and ghm waits up to 90 seconds for it. After that it exits 124 with state " +
			"pending, and the same command waits on. GitHub then rebases the branches above onto the base branch, so fetch " +
			"them before you go on. No branch is deleted, here or on GitHub.\n\n" +
			"Only the commits that ghm has seen merge. When someone pushes in between, nothing merges, and ghm exits 9.\n\n" +
			"Exits 0 when it merged, also when it had merged before (already_merged is true then). Otherwise nothing merged:\n" +
			"  5   not_in_stack   the pull request is in no stack\n" +
			"  8   ci_failed      a required check failed\n" +
			"  9   conflict, behind, draft, closed, blocked (a review or another rule), head_moved, merge_in_progress,\n" +
			"      not_mergeable or merge_failed (the message has GitHub's reason)\n" +
			"  10  pending        a required check has not finished",
		Example: "  ghm stack merge 42 --squash --dry-run --json\n" +
			"  ghm stack merge 42 --squash --yes\n" +
			"  ghm stack merge 7 --merge-method rebase --yes\n" +
			"  ghm stack merge feat/top --merge --yes --json state,sha,pull_requests",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryIrreversible, asksLaterKey: ""},
	}
	out := output.BindObject(cmd, stackMergeFields)
	flags := cmd.Flags()
	flags.BoolVar(&f.merge, "merge", false, "Merge the commits with the base branch")
	flags.BoolVar(&f.squash, "squash", false, "Squash the commits of each pull request into one commit and merge it into the base branch")
	flags.BoolVar(&f.rebase, "rebase", false, "Rebase the commits onto the base branch")
	flags.StringVar(&method, "merge-method", "", "Merge `method`: merge, squash or rebase")
	flags.BoolVarP(&a.yes, "yes", "y", false, yesUsage)
	cmd.MarkFlagsMutuallyExclusive("merge", "squash", "rebase", "merge-method")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		switch method {
		case "":
		case "merge":
			f.merge = true
		case "squash":
			f.squash = true
		case "rebase":
			f.rebase = true
		default:
			return output.UsageError(fmt.Sprintf("invalid --merge-method %q", method), "use merge, squash or rebase")
		}
		run := &prMerge{app: a, flags: f, json: out.JSON(), stack: true}
		return run.runAndPrint(cmd.Context(), out, args[0])
	}
	return cmd
}

// readStack reads what merging the stack up to t would do. A number that no
// pull request has can be that of a stack, which then merges up to its top.
func (p *prMerge) readStack(ctx context.Context, t prTarget, arg string) error {
	err := p.read(ctx, t)
	_, notNumber := strconv.Atoi(strings.TrimPrefix(arg, "#"))
	if err != nil && notNumber == nil && output.Classify(err).Code == output.NotFound {
		switch top, stackErr := stackTop(ctx, t); {
		case stackErr == nil:
			t.number = top
			err = p.read(ctx, t)
		case !isStatus(stackErr, http.StatusNotFound):
			err = stackErr
		}
	}
	if err != nil {
		return err
	}
	if !p.m.stacked {
		n := p.m.pr().Number
		return &output.Error{Code: output.NotFound, Kind: "not_in_stack",
			Message: fmt.Sprintf("pull request #%d is not in a GitHub stack", n),
			Hint:    fmt.Sprintf("merge it alone with `ghm pr merge %d -R %s`", n, t.base)}
	}
	return nil
}

// stackTop is the number of the top pull request of the stack whose number t
// has.
func stackTop(ctx context.Context, t prTarget) (int, error) {
	api := ghclient.NewConditional(t.client, requestTimeout)
	api.APIVersion = asyncMergeVersion
	var stack github.PullRequestStackDetails
	if err := api.Get(ctx, fmt.Sprintf("repos/%s/stacks/%d", t.base, t.number), &stack); err != nil {
		return 0, err
	}
	if len(stack.PullRequests) == 0 {
		return 0, &output.Error{Code: output.NotFound, Kind: "not_found", Message: fmt.Sprintf("stack #%d has no pull requests", t.number)}
	}
	// GitHub lists them from the bottom up.
	return stack.PullRequests[len(stack.PullRequests)-1].Number, nil
}
