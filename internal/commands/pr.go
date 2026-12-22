package commands

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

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
		Example: "  ghm pr create --fill\n  ghm pr list --author @me\n  ghm pr view 123\n  ghm pr context --json\n  ghm pr merge 123 --squash --yes",
	}
	cmd.AddCommand(newPRCreate(a), newPRList(a), newPRView(a), newPRContext(a), newPROpen(a), newPRDiff(a), newPRCheckout(a), newPRSync(a), newPRMerge(a), newPRUpdateBranch(a), newPRReview(a), newPRReady(a), newCIStatus(a, "checks"))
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
	Mergeable, MergeStateStatus          string
	Additions, Deletions, ChangedFiles   int
	Comments                             connection[comment]
	Commits                              connection[struct {
		Commit struct {
			Oid               string
			StatusCheckRollup struct{ Contexts connection[checkContext] }
		}
	}]
}

// checkContexts are the checks of the head commit.
func (p pullRequest) checkContexts() []checkContext {
	if len(p.Commits.Nodes) == 0 {
		return nil
	}
	return p.Commits.Nodes[0].Commit.StatusCheckRollup.Contexts.Nodes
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

var prViewFields = slices.Concat(prFields, []output.Field[pullRequest]{
	{Name: "mergeable", Get: func(p pullRequest) any { return p.Mergeable }},
	{Name: "mergeStateStatus", Get: func(p pullRequest) any { return p.MergeStateStatus }},
	{Name: "additions", Get: func(p pullRequest) any { return p.Additions }},
	{Name: "deletions", Get: func(p pullRequest) any { return p.Deletions }},
	{Name: "changedFiles", Get: func(p pullRequest) any { return p.ChangedFiles }},
	{Name: "statusCheckRollup", Get: func(p pullRequest) any { return rollup(p.checkContexts()) }},
	{Name: "comments", Get: func(p pullRequest) any { return p.Comments.Nodes }},
})

const (
	prSelection = `id number title state url body isDraft closed createdAt updatedAt closedAt mergedAt ` +
		`headRefName headRefOid baseRefName reviewDecision author{` + actorFields + `} ` +
		labelsFields + ` ` + assigneesFields + ` ` + milestoneFields
	prListQuery = `query($owner:String!,$repo:String!,$states:[PullRequestState!],$base:String,$head:String,$first:Int!,$after:String){` +
		`repository(owner:$owner,name:$repo){pullRequests(states:$states,baseRefName:$base,headRefName:$head,` +
		`first:$first,after:$after,orderBy:{field:CREATED_AT,direction:DESC}){nodes{` + prSelection + `} ` + pageInfoFields + `}}}`
	prSearchQuery = `query($q:String!,$first:Int!,$after:String){search(query:$q,type:ISSUE,first:$first,after:$after){` +
		`nodes{...on PullRequest{` + prSelection + `}} ` + pageInfoFields + `}}`
	prViewQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$number){` +
		prSelection + ` mergeable mergeStateStatus additions deletions changedFiles ` + commentsFields +
		` commits(last:1){nodes{commit{statusCheckRollup{contexts(first:100){nodes{` + checkContextFields + `}}}}}}}}}`
	prForBranchQuery = `query($owner:String!,$repo:String!,$head:String!){repository(owner:$owner,name:$repo){` +
		`pullRequests(headRefName:$head,first:30,orderBy:{field:CREATED_AT,direction:DESC}){nodes{number state headRepositoryOwner{login}}}}}`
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
		base, c, err := a.baseClient(ctx, repo.Repo{})
		if err != nil {
			return err
		}
		prs, err := listPRs(ctx, c, base, f)
		if err != nil {
			return err
		}
		out.Empty = f.none("pull requests", base)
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

func newPRView(a *app) *cobra.Command {
	var comments, web bool
	cmd := &cobra.Command{
		Use:   "view [<number> | <url> | <branch>]",
		Short: "Show a pull request and whether it can merge",
		Long: "Show a pull request: its details, whether it can merge (mergeable, mergeStateStatus, reviewDecision, " +
			"and how its checks and required checks stand), and its body.\n\n" +
			"Without an argument, show the pull request whose head is the current branch, preferring an open one.",
		Example: "  ghm pr view\n" +
			"  ghm pr view 123 --comments\n" +
			"  ghm pr view https://github.com/owner/repo/pull/123\n" +
			"  ghm pr view my-branch --json number,mergeable,mergeStateStatus,reviewDecision\n" +
			"  ghm pr view 123 --web",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, tableOf(prViewFields, "title", "number", "state", "author", "url", "baseRefName", "headRefName",
		"isDraft", "labels", "assignees", "milestone", "reviewDecision", "mergeable", "mergeStateStatus"))
	cmd.Flags().BoolVarP(&comments, "comments", "c", false, "Show the comments after the body")
	cmd.Flags().BoolVarP(&web, "web", "w", false, "Open the pull request in the browser")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		if web {
			return a.browsePR(ctx, t)
		}
		var data struct {
			Repository struct{ PullRequest pullRequest }
		}
		if err := ghclient.GraphQL(ctx, t.client, prViewQuery, t.vars(), &data); err != nil {
			return err
		}
		pr := data.Repository.PullRequest
		if err := out.Print(a.io, pr); err != nil || out.JSON() {
			return err
		}
		fmt.Fprintf(a.io.Out, "checks:\t%s\nrequired checks:\t%s\n--\n%s\n",
			summary(ciChecks(pr.checkContexts(), false)), summary(ciChecks(pr.checkContexts(), true)), pr.Body)
		if comments {
			printComments(a.io.Out, pr.Comments.Nodes)
		}
		return nil
	}
	return cmd
}

func optionalArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

type prTarget struct {
	base   repo.Repo
	client *github.Client
	number int
}

func (t prTarget) vars() map[string]any {
	return map[string]any{"owner": t.base.Owner, "repo": t.base.Name, "number": t.number}
}

// resolvePR finds the pull request that arg names by number, URL or branch,
// or without arg, the one for the current branch.
func (a *app) resolvePR(ctx context.Context, arg string) (prTarget, error) {
	r, isRef, err := parseRef(arg, "pull")
	if err != nil {
		return prTarget{}, err
	}
	var current string
	if arg == "" {
		current, err = repo.CurrentBranch(ctx)
		if errors.Is(err, repo.ErrDetachedHead) {
			return prTarget{}, &output.Error{Code: output.Usage, Kind: "detached_head", Message: err.Error(),
				Hint: "pass a pull request number, URL or branch"}
		}
		if err != nil {
			return prTarget{}, err
		}
	}
	base, c, err := a.baseClient(ctx, r.base)
	if err != nil {
		return prTarget{}, err
	}
	t := prTarget{base, c, r.number}
	switch {
	case isRef:
	case arg != "":
		t.number, err = prForBranch(ctx, c, base, arg, "")
	default:
		t.number, err = prForCurrentBranch(ctx, c, base, current)
	}
	return t, err
}

// prForCurrentBranch finds the pull request of the local branch. A branch
// with a pushRemote, as pr checkout makes, can have another name than the
// pull request's, or come from a fork whose branch has a common name.
func prForCurrentBranch(ctx context.Context, c *github.Client, base repo.Repo, branch string) (int, error) {
	config, err := repo.ReadBranchConfig(ctx, branch)
	if err != nil {
		return 0, err
	}
	if config.PushRemote == "" {
		return prForBranch(ctx, c, base, branch, "")
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return 0, err
	}
	if from, ok := repo.FindRemote(remotes, config.Remote); ok && from.Is(base) {
		var number int
		if _, err := fmt.Sscanf(config.Merge, "refs/pull/%d/head", &number); err == nil {
			return number, nil
		}
	}
	remote, name, err := repo.PushTarget(ctx, branch)
	if err != nil {
		return 0, err
	}
	head, _ := repo.FindRemote(remotes, remote)
	return prForBranch(ctx, c, base, name, head.Owner)
}

// prForBranch finds the newest pull request whose head is branch, preferring
// an open one, as gh does. owner, unless it is "", is whose branch it is.
func prForBranch(ctx context.Context, c *github.Client, base repo.Repo, branch, owner string) (int, error) {
	type found struct {
		Number              int
		State               string
		HeadRepositoryOwner login
	}
	var data struct {
		Repository struct{ PullRequests connection[found] }
	}
	vars := map[string]any{"owner": base.Owner, "repo": base.Name, "head": branch}
	if err := ghclient.GraphQL(ctx, c, prForBranchQuery, vars, &data); err != nil {
		return 0, err
	}
	prs := slices.DeleteFunc(data.Repository.PullRequests.Nodes, func(pr found) bool {
		return owner != "" && !strings.EqualFold(pr.HeadRepositoryOwner.Login, owner)
	})
	if len(prs) == 0 {
		return 0, &output.Error{Code: output.NotFound, Kind: "not_found",
			Message: fmt.Sprintf("no pull request found for branch %q", branch),
			Hint:    "push the branch and open a pull request for it, or pass a pull request number or URL"}
	}
	for _, pr := range prs {
		if pr.State == "OPEN" {
			return pr.Number, nil
		}
	}
	return prs[0].Number, nil
}

// ref is a pull request or issue given by number or URL. A URL names its
// repository too.
type ref struct {
	base   repo.Repo
	number int
}

// parseRef parses "123", "#123", or a URL whose path is
// /OWNER/REPO/<kind>/123, where kind is "pull" or "issues". ok is false when
// arg is none of these, such as a branch name.
func parseRef(arg, kind string) (r ref, ok bool, err error) {
	if n, err := strconv.Atoi(strings.TrimPrefix(arg, "#")); err == nil && n > 0 {
		return ref{number: n}, true, nil
	}
	u, err := url.Parse(arg)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ref{}, false, nil
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) >= 4 && parts[2] == kind {
		if n, err := strconv.Atoi(parts[3]); err == nil && n > 0 {
			base, err := repo.Parse(u.Host + "/" + parts[0] + "/" + parts[1])
			return ref{base, n}, true, err
		}
	}
	return ref{}, false, output.UsageError(fmt.Sprintf("%q is not a URL of the form https://github.com/OWNER/REPO/%s/NUMBER", arg, kind), "")
}
