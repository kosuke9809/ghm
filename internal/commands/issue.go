package commands

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

func newIssue(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issue",
		Short: "Work with issues",
		Example: "  ghm issue list --assignee @me\n  ghm issue view 123\n  ghm issue comment 123 --body \"Fixed in v1.2\"\n" +
			"  ghm issue edit 123 --body-file body.md",
	}
	cmd.AddCommand(newIssueList(a), newIssueView(a), newIssueComment(a), newIssueEdit(a), newIssueCreate(a), newIssueClose(a), newIssueReopen(a))
	return cmd
}

type issue struct {
	ID, URL, Title, Body, State, StateReason string
	Number                                   int
	Closed                                   bool
	CreatedAt, UpdatedAt                     string
	ClosedAt                                 *string
	Author                                   actor
	Labels                                   connection[label]
	Assignees                                connection[user]
	Milestone                                *milestone
	Comments                                 connection[comment]
	UserContentEdits                         struct{ TotalCount int }
}

var issueFields = []output.Field[issue]{
	{Name: "number", Get: func(i issue) any { return i.Number }},
	{Name: "title", Get: func(i issue) any { return i.Title }},
	{Name: "state", Get: func(i issue) any { return i.State }},
	{Name: "stateReason", Get: func(i issue) any { return i.StateReason }},
	{Name: "author", Get: func(i issue) any { return i.Author }},
	{Name: "url", Get: func(i issue) any { return i.URL }},
	{Name: "labels", Get: func(i issue) any { return list[label](i.Labels.Nodes) }},
	{Name: "assignees", Get: func(i issue) any { return list[user](i.Assignees.Nodes) }},
	{Name: "milestone", Get: func(i issue) any { return i.Milestone }},
	{Name: "body", Get: func(i issue) any { return i.Body }},
	{Name: "createdAt", Get: func(i issue) any { return i.CreatedAt }},
	{Name: "updatedAt", Get: func(i issue) any { return i.UpdatedAt }},
	{Name: "closedAt", Get: func(i issue) any { return i.ClosedAt }},
	{Name: "closed", Get: func(i issue) any { return i.Closed }},
	{Name: "id", Get: func(i issue) any { return i.ID }},
}

var issueViewFields = slices.Concat(issueFields, []output.Field[issue]{
	{Name: "comments", Get: func(i issue) any { return i.Comments.Nodes }},
})

const (
	issueSelection = `id number title state stateReason url body closed createdAt updatedAt closedAt author{` + actorFields + `} ` +
		labelsFields + ` ` + assigneesFields + ` ` + milestoneFields
	issueListQuery = `query($owner:String!,$repo:String!,$states:[IssueState!],$first:Int!,$after:String){` +
		`repository(owner:$owner,name:$repo){issues(states:$states,first:$first,after:$after,orderBy:{field:CREATED_AT,direction:DESC}){` +
		`nodes{` + issueSelection + ` comments{totalCount}} ` + pageInfoFields + `}}}`
	issueSearchQuery = `query($q:String!,$first:Int!,$after:String){search(query:$q,type:ISSUE,first:$first,after:$after){` +
		`nodes{...on Issue{` + issueSelection + ` comments{totalCount}}} ` + pageInfoFields + `}}`
	issueViewQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){issue(number:$number){` +
		issueSelection + ` ` + commentsFields + ` userContentEdits(first:1){totalCount}}}}`
	milestoneQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){milestone(number:$number){title}}}`
)

var issueStates = map[string][]string{
	"open":   {"OPEN"},
	"closed": {"CLOSED"},
	"all":    {"OPEN", "CLOSED"},
}

func newIssueList(a *app) *cobra.Command {
	var f listFilter
	var interactive bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List issues in the base repository",
		Long: "List issues in the base repository, newest first. Without flags, list the 20 most recent open ones.\n\n" +
			"--assignee, --author, --mention, --label, --milestone and --search go through GitHub search with gh's " +
			"query semantics, where @me stands for you.\n\n" +
			"With --interactive, go through them on a screen: read an issue and its comments, comment on it, close or reopen it. " +
			"It is for a person at a terminal.",
		Example: "  ghm issue list\n" +
			"  ghm issue list -i\n" +
			"  ghm issue list --assignee @me\n" +
			"  ghm issue list --label bug --label \"help wanted\"\n" +
			"  ghm issue list --milestone \"The big 1.0\" --state all\n" +
			"  ghm issue list --search \"error no:assignee sort:created-asc\" --json number,title,labels",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, tableOf(issueFields, "number", "title", "state", "labels", "updatedAt"))
	flags := cmd.Flags()
	flags.StringVarP(&f.state, "state", "s", "open", "Filter by state: {open|closed|all}")
	flags.StringVarP(&f.assignee, "assignee", "a", "", "Filter by assignee, @me for you")
	flags.StringVarP(&f.author, "author", "A", "", "Filter by author, @me for you")
	flags.StringVar(&f.mention, "mention", "", "Filter by mention, @me for you")
	flags.StringSliceVarP(&f.labels, "label", "l", nil, "Filter by label; repeat to require several")
	flags.StringVarP(&f.milestone, "milestone", "m", "", "Filter by milestone number or title")
	flags.StringVarP(&f.query, "search", "S", "", "Search issues with a GitHub search `query`")
	flags.IntVarP(&f.limit, "limit", "L", 20, "Maximum number of issues to fetch")
	flags.BoolVarP(&interactive, "interactive", "i", false, "Read, comment on and close them on a screen")
	_ = flags.SetAnnotation("interactive", categoryKey, []string{categoryRemoteWrite})
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := f.check(issueStates); err != nil {
			return err
		}
		if interactive {
			if err := a.canShowIssues(out.JSON()); err != nil {
				return err
			}
		}
		ctx := cmd.Context()
		base, c, err := a.baseClient(ctx, repo.Repo{})
		if err != nil {
			return err
		}
		issues, err := listIssues(ctx, c, base, f)
		if err != nil {
			return err
		}
		if interactive && len(issues) > 0 {
			return a.showIssues(cmd, &issueScreen{app: a, client: c, base: base, filter: f}, issues)
		}
		out.Empty = f.none("issues", base)
		return out.Print(a.io, issues)
	}
	return cmd
}

func listIssues(ctx context.Context, c *github.Client, base repo.Repo, f listFilter) ([]issue, error) {
	if n, err := strconv.Atoi(f.milestone); err == nil {
		var data struct {
			Repository struct{ Milestone *milestone }
		}
		if err := ghclient.GraphQL(ctx, c, milestoneQuery, map[string]any{"owner": base.Owner, "repo": base.Name, "number": n}, &data); err != nil {
			return nil, err
		}
		if data.Repository.Milestone == nil {
			return nil, &output.Error{Code: output.NotFound, Kind: "not_found",
				Message: fmt.Sprintf("no milestone number %d in %s", n, base), Hint: "pass a milestone's number or title"}
		}
		f.milestone = data.Repository.Milestone.Title
	}
	return paginate(f.limit, func(first int, after *string) (connection[issue], error) {
		vars := map[string]any{"first": first, "after": after}
		if f.needsSearch() {
			vars["q"] = f.searchQuery(base, "issue")
			var data struct{ Search connection[issue] }
			err := ghclient.GraphQL(ctx, c, issueSearchQuery, vars, &data)
			return data.Search, err
		}
		maps.Copy(vars, map[string]any{"owner": base.Owner, "repo": base.Name, "states": issueStates[f.state]})
		var data struct {
			Repository struct{ Issues connection[issue] }
		}
		err := ghclient.GraphQL(ctx, c, issueListQuery, vars, &data)
		return data.Repository.Issues, err
	})
}

func newIssueView(a *app) *cobra.Command {
	var comments bool
	cmd := &cobra.Command{
		Use:   "view {<number> | <url>}",
		Short: "Show an issue",
		Long:  "Show an issue's details and body, and with --comments its comments.",
		Example: "  ghm issue view 123\n" +
			"  ghm issue view 123 --comments\n" +
			"  ghm issue view https://github.com/owner/repo/issues/123\n" +
			"  ghm issue view 123 --json title,state,labels,comments",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, tableOf(issueViewFields, "title", "number", "state", "stateReason", "author", "url",
		"labels", "assignees", "milestone"))
	cmd.Flags().BoolVarP(&comments, "comments", "c", false, "Show the comments after the body")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		r, err := parseIssue(args[0])
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		base, c, err := a.baseClient(ctx, r.base)
		if err != nil {
			return err
		}
		i, err := fetchIssue(ctx, c, base, r.number)
		if err != nil {
			return err
		}
		if err := out.Print(a.io, i); err != nil || out.JSON() {
			return err
		}
		fmt.Fprintf(a.io.Out, "--\n%s\n", i.Body)
		if comments {
			printComments(a.io.Out, i.Comments.Nodes)
		}
		return nil
	}
	return cmd
}

func parseIssue(arg string) (ref, error) {
	r, ok, err := parseRef(arg, "issues")
	if err == nil && !ok {
		err = output.UsageError(fmt.Sprintf("%q is not an issue number or URL", arg),
			"pass a number, or a URL such as https://github.com/OWNER/REPO/issues/123")
	}
	return r, err
}

func fetchIssue(ctx context.Context, c *github.Client, base repo.Repo, number int) (issue, error) {
	var data struct{ Repository struct{ Issue issue } }
	vars := map[string]any{"owner": base.Owner, "repo": base.Name, "number": number}
	err := ghclient.GraphQL(ctx, c, issueViewQuery, vars, &data)
	return data.Repository.Issue, err
}
