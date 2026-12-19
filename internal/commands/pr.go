package commands

import (
	"context"
	"maps"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

func newPR(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "pr",
		Short:   "Work with pull requests",
		Example: "  ghm pr list --author @me\n  ghm pr view 123",
	}
	cmd.AddCommand(newPRList(a))
	return cmd
}

type pullRequest struct {
	ID, URL, Title, Body, State          string
	Number                               int
	IsDraft, Closed                      bool
	CreatedAt, UpdatedAt                 string
	ClosedAt, MergedAt                   *string
	HeadRefName, HeadRefOid, BaseRefName string
	ReviewDecision                       string
	Author                               actor
	Labels                               connection[label]
	Assignees                            connection[user]
	Milestone                            *milestone
}

var prFields = []output.Field[pullRequest]{
	{Name: "number", Get: func(p pullRequest) any { return p.Number }},
	{Name: "title", Get: func(p pullRequest) any { return p.Title }},
	{Name: "state", Get: func(p pullRequest) any { return p.State }},
	{Name: "author", Get: func(p pullRequest) any { return p.Author }},
	{Name: "url", Get: func(p pullRequest) any { return p.URL }},
	{Name: "baseRefName", Get: func(p pullRequest) any { return p.BaseRefName }},
	{Name: "headRefName", Get: func(p pullRequest) any { return p.HeadRefName }},
	{Name: "headRefOid", Get: func(p pullRequest) any { return p.HeadRefOid }},
	{Name: "isDraft", Get: func(p pullRequest) any { return p.IsDraft }},
	{Name: "labels", Get: func(p pullRequest) any { return list[label](p.Labels.Nodes) }},
	{Name: "assignees", Get: func(p pullRequest) any { return list[user](p.Assignees.Nodes) }},
	{Name: "milestone", Get: func(p pullRequest) any { return p.Milestone }},
	{Name: "reviewDecision", Get: func(p pullRequest) any { return p.ReviewDecision }},
	{Name: "body", Get: func(p pullRequest) any { return p.Body }},
	{Name: "createdAt", Get: func(p pullRequest) any { return p.CreatedAt }},
	{Name: "updatedAt", Get: func(p pullRequest) any { return p.UpdatedAt }},
	{Name: "closedAt", Get: func(p pullRequest) any { return p.ClosedAt }},
	{Name: "mergedAt", Get: func(p pullRequest) any { return p.MergedAt }},
	{Name: "closed", Get: func(p pullRequest) any { return p.Closed }},
	{Name: "id", Get: func(p pullRequest) any { return p.ID }},
}

const (
	prSelection = `id number title state url body isDraft closed createdAt updatedAt closedAt mergedAt ` +
		`headRefName headRefOid baseRefName reviewDecision author{` + actorFields + `} ` +
		labelsFields + ` ` + assigneesFields + ` ` + milestoneFields
	prListQuery = `query($owner:String!,$repo:String!,$states:[PullRequestState!],$base:String,$head:String,$first:Int!,$after:String){` +
		`repository(owner:$owner,name:$repo){pullRequests(states:$states,baseRefName:$base,headRefName:$head,` +
		`first:$first,after:$after,orderBy:{field:CREATED_AT,direction:DESC}){nodes{` + prSelection + `} ` + pageInfoFields + `}}}`
	prSearchQuery = `query($q:String!,$first:Int!,$after:String){search(query:$q,type:ISSUE,first:$first,after:$after){` +
		`nodes{...on PullRequest{` + prSelection + `}} ` + pageInfoFields + `}}`
)

var prStates = map[string][]string{
	"open":   {"OPEN"},
	"closed": {"CLOSED", "MERGED"},
	"merged": {"MERGED"},
	"all":    {"OPEN", "CLOSED", "MERGED"},
}

func newPRList(a *app) *cobra.Command {
	var f listFilter
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List pull requests in the base repository",
		Long: "List pull requests in the base repository, newest first. Without flags, list the 20 most recent open ones.\n\n" +
			"--author, --assignee, --label and --search go through GitHub search with gh's query semantics, " +
			"where @me stands for you.",
		Example: "  ghm pr list\n" +
			"  ghm pr list --author @me --state all\n" +
			"  ghm pr list --label bug --label \"priority 1\"\n" +
			"  ghm pr list --search \"status:success review:required\"\n" +
			"  ghm pr list --state merged --limit 100 --json number,title,mergedAt",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, tableOf(prFields, "number", "title", "headRefName", "state"))
	flags := cmd.Flags()
	flags.StringVarP(&f.state, "state", "s", "open", "Filter by state: {open|closed|merged|all}")
	flags.StringVarP(&f.author, "author", "A", "", "Filter by author, @me for you")
	flags.StringVarP(&f.assignee, "assignee", "a", "", "Filter by assignee, @me for you")
	flags.StringSliceVarP(&f.labels, "label", "l", nil, "Filter by label; repeat to require several")
	flags.StringVarP(&f.base, "base", "B", "", "Filter by base branch")
	flags.StringVarP(&f.head, "head", "H", "", "Filter by head branch")
	flags.StringVarP(&f.query, "search", "S", "", "Search pull requests with a GitHub search `query`")
	flags.IntVarP(&f.limit, "limit", "L", 20, "Maximum number of pull requests to fetch")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := f.check(prStates); err != nil {
			return err
		}
		ctx := cmd.Context()
		base, c, err := a.baseClient(ctx)
		if err != nil {
			return err
		}
		prs, err := listPRs(ctx, c, base, f)
		if err != nil {
			return err
		}
		return out.Print(a.io, prs)
	}
	return cmd
}

func listPRs(ctx context.Context, c *github.Client, base repo.Repo, f listFilter) ([]pullRequest, error) {
	return paginate(f.limit, func(first int, after *string) (connection[pullRequest], error) {
		vars := map[string]any{"first": first, "after": after}
		if f.needsSearch() {
			vars["q"] = f.searchQuery(base, "pr")
			var data struct{ Search connection[pullRequest] }
			err := ghclient.GraphQL(ctx, c, prSearchQuery, vars, &data)
			return data.Search, err
		}
		maps.Copy(vars, map[string]any{
			"owner": base.Owner, "repo": base.Name, "states": prStates[f.state],
			"base": optional(f.base), "head": optional(f.head),
		})
		var data struct {
			Repository struct{ PullRequests connection[pullRequest] }
		}
		err := ghclient.GraphQL(ctx, c, prListQuery, vars, &data)
		return data.Repository.PullRequests, err
	})
}
