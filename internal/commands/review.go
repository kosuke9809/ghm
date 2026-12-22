package commands

import (
	"context"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

func newReview(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "review",
		Short:   "Work with pull request reviews",
		Example: "  ghm review comments\n  ghm review comments 123 --all\n  ghm review reply PRRT_kwDOabc --body \"Fixed\"\n  ghm review resolve PRRT_kwDOabc",
	}
	cmd.AddCommand(newReviewComments(a), newReviewReply(a), newReviewResolve(a))
	return cmd
}

type reviewThread struct {
	ID                     string
	Path                   string
	Line                   *int
	IsOutdated, IsResolved bool
	Comments               connection[threadComment]
}

type threadComment struct {
	Author    login  `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	URL       string `json:"url"`
}

func (t reviewThread) first() threadComment {
	if len(t.Comments.Nodes) == 0 {
		return threadComment{}
	}
	return t.Comments.Nodes[0]
}

var reviewThreadFields = []output.Field[reviewThread]{
	{Name: "id", Get: func(t reviewThread) any { return t.ID }},
	{Name: "path", Get: func(t reviewThread) any { return t.Path }},
	{Name: "line", Get: func(t reviewThread) any { return t.Line }},
	{Name: "isOutdated", Get: func(t reviewThread) any { return t.IsOutdated }},
	{Name: "isResolved", Get: func(t reviewThread) any { return t.IsResolved }},
	{Name: "url", Get: func(t reviewThread) any { return t.first().URL }},
	{Name: "author", Get: func(t reviewThread) any { return t.first().Author }},
	{Name: "body", Get: func(t reviewThread) any { return t.first().Body }},
	{Name: "comments", Get: func(t reviewThread) any { return t.Comments.Nodes }},
}

const reviewThreadSelection = `id path line isOutdated isResolved comments(first:100){nodes{author{login} body createdAt url}}`

// listThreads returns every review thread of t, with the fields selection
// asks for.
func listThreads[T any](ctx context.Context, t prTarget, selection string) ([]T, error) {
	query := `query($owner:String!,$repo:String!,$number:Int!,$first:Int!,$after:String){` +
		`repository(owner:$owner,name:$repo){pullRequest(number:$number){reviewThreads(first:$first,after:$after){` +
		`nodes{` + selection + `} ` + pageInfoFields + `}}}}`
	return paginate(0, func(first int, after *string) (connection[T], error) {
		vars := t.vars()
		vars["first"], vars["after"] = first, after
		var data struct {
			Repository struct {
				PullRequest struct{ ReviewThreads connection[T] }
			}
		}
		err := ghclient.GraphQL(ctx, t.client, query, vars, &data)
		return data.Repository.PullRequest.ReviewThreads, err
	})
}

func newReviewComments(a *app) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "comments [<number> | <url> | <branch>]",
		Short: "List the unresolved review threads of a pull request",
		Long: "List the review threads of a pull request that are not resolved, each with its first comment and its replies. " +
			"--all adds the resolved ones. Without an argument, use the pull request whose head is the current branch.\n\n" +
			"id is the thread's GraphQL node ID, which `ghm review reply` and `ghm review resolve` take. " +
			"url, author and body are those of its first comment.",
		Example: "  ghm review comments\n" +
			"  ghm review comments 123 --all\n" +
			"  ghm review comments --json id,path,line,body\n" +
			"  ghm review comments --json --jq '.[] | select(.isOutdated | not) | .url'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, tableOf(reviewThreadFields, "id", "path", "line", "author", "body"))
	cmd.Flags().BoolVar(&all, "all", false, "Include resolved threads")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		threads, err := t.reviewThreads(ctx, all)
		if err != nil {
			return err
		}
		out.Empty = fmt.Sprintf("No unresolved review threads on #%d", t.number)
		if all {
			out.Empty = fmt.Sprintf("No review threads on #%d", t.number)
		}
		return out.Print(a.io, threads)
	}
	return cmd
}

// reviewThreads are the unresolved review threads of t, or with all, also the
// resolved ones.
func (t prTarget) reviewThreads(ctx context.Context, all bool) ([]reviewThread, error) {
	threads, err := listThreads[reviewThread](ctx, t, reviewThreadSelection)
	if all {
		return threads, err
	}
	return slices.DeleteFunc(threads, func(t reviewThread) bool { return t.IsResolved }), err
}
