package commands

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// GitHub search returns no more results than this, however many match.
const maxSearchResults = 1000

func newSearch(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search",
		Short: "Search pull requests, issues and code across GitHub",
		Long: "Search pull requests, issues and code across GitHub. It needs no git repository.\n\n" +
			"Arguments are search keywords in GitHub's search syntax, so they may hold qualifiers such as label:bug. " +
			"An argument with spaces is one phrase. Put -- before an argument that starts with a hyphen, " +
			"such as -label:bug, which leaves out what matches.\n\n" +
			"Search has its own rate limit, lower than that of the rest of the API: 30 requests a minute for pull requests " +
			"and issues, 10 for code, and 10 for --search-type semantic or hybrid. Each 100 results take one request, and GitHub returns at most 1000 results.",
		Example: "  ghm search prs --review-requested @me --state open\n" +
			"  ghm search issues \"broken feature\" --repo owner/repo\n" +
			"  ghm search code panic --owner my-org --language go\n" +
			"  ghm search issues -- crash -label:bug",
	}
	cmd.AddCommand(newSearchPRs(a), newSearchIssues(a), newSearchCode(a))
	return cmd
}

// searchFlag is a flag that filters a search by a qualifier.
type searchFlag struct {
	name, short, key, usage string
	repeat                  repeat
	// allowed lists the values the flag takes. Nil allows any.
	allowed []string
	// term makes the term for a value. Nil makes key:value.
	term func(value string) (string, error)
}

// repeat says whether a flag may be given more than once, and whether a
// result must match all of its values or any.
type repeat int

const (
	once repeat = iota
	matchAll
	matchAny
)

// searchSwitch is a boolean flag that adds the term on, or off when it is set
// to false.
type searchSwitch struct{ name, usage, on, off string }

var (
	repoFlag = searchFlag{name: "repo", short: "R", usage: "Filter by repository, in `OWNER/REPO` format; repeat to search several",
		repeat: matchAny, term: func(s string) (string, error) {
			r, err := repo.Parse(s)
			return searchTerm("repo", r.String()), err
		}}
	ownerFlag = searchFlag{name: "owner", key: "user", usage: "Filter by repository owner; repeat to search several", repeat: matchAny}
)

// issueFilters are the flags that search prs and search issues share.
var issueFilters = []searchFlag{
	{name: "app", usage: "Filter by the GitHub App that is the author",
		term: func(s string) (string, error) { return searchTerm("author", "app/"+s), nil }},
	{name: "assignee", key: "assignee", usage: "Filter by assignee, @me for you"},
	{name: "author", key: "author", usage: "Filter by author, @me for you"},
	{name: "closed", key: "closed", usage: "Filter by `date` closed, such as \">2026-01-31\""},
	{name: "commenter", key: "commenter", usage: "Filter by `user` who commented"},
	{name: "comments", key: "comments", usage: "Filter by `number` of comments, such as \">100\""},
	{name: "created", key: "created", usage: "Filter by `date` created"},
	{name: "interactions", key: "interactions", usage: "Filter by `number` of reactions and comments"},
	{name: "involves", key: "involves", usage: "Filter by `user` involved"},
	{name: "label", key: "label", usage: "Filter by label; repeat to require several", repeat: matchAll},
	{name: "language", key: "language", usage: "Filter by the repository's coding language"},
	{name: "match", key: "in", usage: "Search only these fields: {title|body|comments}", repeat: matchAny,
		allowed: []string{"title", "body", "comments"}},
	{name: "mentions", key: "mentions", usage: "Filter by `user` mentioned"},
	{name: "milestone", key: "milestone", usage: "Filter by milestone `title`"},
	ownerFlag,
	{name: "project", key: "project", usage: "Filter by project board, in `owner/number` format"},
	{name: "reactions", key: "reactions", usage: "Filter by `number` of reactions"},
	repoFlag,
	{name: "state", key: "state", usage: "Filter by state: {open|closed}", allowed: []string{"open", "closed"}},
	{name: "team-mentions", key: "team", usage: "Filter by `team` mentioned"},
	{name: "updated", key: "updated", usage: "Filter by `date` last updated"},
	{name: "visibility", key: "is", usage: "Filter by repository visibility: {public|private|internal}", repeat: matchAny,
		allowed: []string{"public", "private", "internal"}},
}

var issueSwitches = []searchSwitch{
	{"archived", "Filter by whether the repository is archived {true|false}", "archived:true", "archived:false"},
	{"locked", "Filter by whether the conversation is locked", "is:locked", "is:unlocked"},
	{"no-assignee", "Filter by missing assignee", "no:assignee", ""},
	{"no-label", "Filter by missing label", "no:label", ""},
	{"no-milestone", "Filter by missing milestone", "no:milestone", ""},
	{"no-project", "Filter by missing project", "no:project", ""},
}

var prFilters = slices.Concat(issueFilters, []searchFlag{
	{name: "base", short: "B", key: "base", usage: "Filter by base branch"},
	{name: "checks", key: "status", usage: "Filter by state of the checks: {pending|success|failure}",
		allowed: []string{"pending", "success", "failure"}},
	{name: "head", short: "H", key: "head", usage: "Filter by head branch"},
	{name: "merged-at", key: "merged", usage: "Filter by `date` merged"},
	{name: "review", key: "review", usage: "Filter by review state: {none|required|approved|changes_requested}",
		allowed: []string{"none", "required", "approved", "changes_requested"}},
	{name: "review-requested", usage: "Filter by `user` or org/team asked to review, @me for you",
		term: func(s string) (string, error) {
			if strings.Contains(s, "/") {
				return searchTerm("team-review-requested", s), nil
			}
			return searchTerm("review-requested", s), nil
		}},
	{name: "reviewed-by", key: "reviewed-by", usage: "Filter by `user` who reviewed"},
})

var prSwitches = slices.Concat(issueSwitches, []searchSwitch{
	{"draft", "Filter by whether the pull request is a draft", "draft:true", "draft:false"},
	{"merged", "Filter by whether the pull request is merged", "is:merged", "is:unmerged"},
})

// search holds the flags of one search command.
type search struct {
	filters     []searchFlag
	switches    []searchSwitch
	limit       int
	sort, order string
	web         bool
}

func bindSearch(cmd *cobra.Command, filters []searchFlag, switches []searchSwitch) *search {
	s := &search{filters: filters, switches: switches}
	flags := cmd.Flags()
	for _, f := range filters {
		if f.repeat == once {
			flags.StringP(f.name, f.short, "", f.usage)
		} else {
			flags.StringSliceP(f.name, f.short, nil, f.usage)
		}
	}
	for _, w := range switches {
		flags.Bool(w.name, false, w.usage)
	}
	flags.IntVarP(&s.limit, "limit", "L", 20, "Maximum number of results to fetch, up to 1000")
	flags.BoolVarP(&s.web, "web", "w", false, "Open the search in the browser")
	return s
}

var searchSorts = []string{"comments", "created", "interactions", "reactions", "reactions-+1", "reactions--1", "reactions-heart",
	"reactions-smile", "reactions-tada", "reactions-thinking_face", "updated"}

func (s *search) bindSort(flags *pflag.FlagSet) {
	flags.StringVar(&s.sort, "sort", "", "Sort by {"+strings.Join(searchSorts, "|")+"} (default best match)")
	flags.StringVar(&s.order, "order", "", "Order of the results with --sort: {asc|desc} (default desc)")
}

// query checks cmd's flags and makes the query they and the keywords ask for.
func (s *search) query(cmd *cobra.Command, keywords []string) (searchQuery, error) {
	flags := cmd.Flags()
	if len(keywords) == 0 && flags.NFlag() == 0 {
		return searchQuery{}, output.UsageError("nothing to search for", "pass search keywords or flags; see `"+cmd.CommandPath()+" --help`")
	}
	if s.limit < 1 || s.limit > maxSearchResults {
		return searchQuery{}, output.UsageError(fmt.Sprintf("invalid --limit %d", s.limit),
			fmt.Sprintf("use a number from 1 to %d, the most GitHub search returns", maxSearchResults))
	}
	if err := errors.Join(oneOf("sort", s.sort, searchSorts), oneOf("order", s.order, []string{"asc", "desc"})); err != nil {
		return searchQuery{}, err
	}
	q := searchQuery{keywords: keywords}
	for _, f := range s.filters {
		if err := f.addTo(&q, flags); err != nil {
			return searchQuery{}, err
		}
	}
	for _, w := range s.switches {
		if !flags.Changed(w.name) {
			continue
		}
		term := w.off
		if on, _ := flags.GetBool(w.name); on {
			term = w.on
		}
		if term != "" {
			q.add(term)
		}
	}
	return q, nil
}

func (f searchFlag) addTo(q *searchQuery, flags *pflag.FlagSet) error {
	var values []string
	if f.repeat == once {
		value, _ := flags.GetString(f.name)
		values = []string{value}
	} else {
		values, _ = flags.GetStringSlice(f.name)
	}
	var terms []string
	for _, value := range values {
		if value == "" {
			continue
		}
		if f.allowed != nil {
			if err := oneOf(f.name, value, f.allowed); err != nil {
				return err
			}
		}
		term := searchTerm(f.key, value)
		if f.term != nil {
			var err error
			if term, err = f.term(value); err != nil {
				return err
			}
		}
		terms = append(terms, term)
	}
	if f.repeat == matchAny {
		q.add(terms...)
		return nil
	}
	for _, term := range terms {
		q.add(term)
	}
	return nil
}

func oneOf(flag, value string, allowed []string) error {
	if value == "" || slices.Contains(allowed, value) {
		return nil
	}
	return output.UsageError(fmt.Sprintf("invalid --%s %q", flag, value), "use one of "+strings.Join(allowed, ", "))
}

func searchTerm(key, value string) string { return key + ":" + searchValue(value) }

// searchQuery is a query in GitHub's search syntax. A result matches every
// one of filters, each of which is a set of alternative terms.
type searchQuery struct {
	keywords []string
	filters  [][]string
}

func (q *searchQuery) add(alternatives ...string) {
	if len(alternatives) > 0 {
		q.filters = append(q.filters, alternatives)
	}
}

// keywordString quotes each keyword as gh does: as a phrase when it has
// spaces, and only after the colon when it is a qualifier.
func (q searchQuery) keywordString() string {
	terms := make([]string, len(q.keywords))
	for i, k := range q.keywords {
		if key, value, ok := strings.Cut(k, ":"); ok {
			terms[i] = searchTerm(key, value)
		} else {
			terms[i] = searchValue(k)
		}
	}
	return strings.Join(terms, " ")
}

// advanced is q for the search of issues and pull requests, which has AND, OR
// and parentheses. The keywords get their own so that an OR among them does
// not reach the filters.
func (q searchQuery) advanced() string {
	var terms []string
	for _, f := range q.filters {
		if len(f) == 1 {
			terms = append(terms, f[0])
		} else {
			terms = append(terms, "("+strings.Join(f, " OR ")+")")
		}
	}
	if k := q.keywordString(); k != "" {
		if len(terms) > 0 {
			k = "( " + k + " )"
		}
		terms = append([]string{k}, terms...)
	}
	return strings.Join(terms, " ")
}

// plain is q for the search of code and for github.com/search. Those have no
// parentheses, and take a repeated qualifier such as repo as alternatives.
func (q searchQuery) plain() string {
	return strings.TrimSpace(q.keywordString() + " " + strings.Join(slices.Concat(q.filters...), " "))
}

// url is the page on github.com that searches kind for q.
func (s *search) url(q searchQuery, kind string) string {
	values := url.Values{"type": {kind}, "q": {q.plain()}}
	if s.sort != "" {
		values.Set("sort", s.sort)
	}
	if s.order != "" {
		values.Set("order", s.order)
	}
	return "https://github.com/search?" + values.Encode()
}

// found is what a search returned, or one page of it. total counts the
// matches GitHub knows of, and incomplete means it ran out of time to look.
type found[T any] struct {
	items      []T
	total      int
	incomplete bool
}

// fetchFound collects up to limit results. page fetches one page.
func fetchFound[T any](limit int, page func(github.ListOptions) (found[T], *github.Response, error)) (found[T], error) {
	all := found[T]{items: []T{}}
	// Every page has the same size, because GitHub counts the offset of a page
	// in pages of the size asked for.
	opts := github.ListOptions{Page: 1, PerPage: min(limit, 100)}
	for {
		got, resp, err := page(opts)
		if err != nil {
			return all, searchError(err)
		}
		all.items = append(all.items, got.items...)
		all.total, all.incomplete = got.total, all.incomplete || got.incomplete
		if len(all.items) >= limit || resp.NextPage == 0 {
			all.items = all.items[:min(limit, len(all.items))]
			return all, nil
		}
		opts.Page = resp.NextPage
	}
}

// searchError says which limit a search ran into, since it is not the one
// that doctor shows.
func searchError(err error) error {
	limited, ok := errors.AsType[*github.RateLimitError](err)
	if !ok {
		return err
	}
	e := output.Classify(err)
	e.Extra["limit"] = limited.Rate.Limit
	e.Hint = fmt.Sprintf("search has its own limit of %d requests a minute, and each 100 results take one; %s", limited.Rate.Limit, e.Hint)
	return e
}

// report tells a person how many results there are, and warns anyone about
// results that are missing though limit did not leave them out.
func (f found[T]) report(io output.IO, limit int, what string) {
	if io.ErrTerminal {
		fmt.Fprintf(io.Err, "Showing %d of %d %s\n", len(f.items), f.total, what)
	}
	if f.incomplete {
		fmt.Fprintln(io.Err, "warning: GitHub ran out of time for this search, so results may be missing; narrow it and try again")
	}
	// GitHub can return a few less than its maximum even when more match.
	if limit == maxSearchResults && f.total > maxSearchResults {
		fmt.Fprintf(io.Err, "warning: GitHub search returned %d of %d results, and never returns more than %d; narrow the search to see the others\n",
			len(f.items), f.total, maxSearchResults)
	}
}

// searchUser prints with --json as gh search prints a user.
type searchUser struct {
	ID    string `json:"id"`
	IsBot bool   `json:"is_bot"`
	Login string `json:"login"`
	Type  string `json:"type"`
	URL   string `json:"url"`
}

func (u searchUser) String() string { return u.Login }

func newSearchUser(u *github.User) searchUser {
	return searchUser{ID: u.GetNodeID(), Login: u.GetLogin(), Type: u.GetType(), URL: u.GetHTMLURL()}
}

// timestamp is t in JSON. Like gh search, it shows a time that is missing as
// the year 1.
func timestamp(t github.Timestamp) string { return t.UTC().Format(time.RFC3339) }

func issueState(i *github.Issue) string {
	if !i.GetPullRequestLinks().GetMergedAt().IsZero() {
		return "merged"
	}
	return i.GetState()
}

var searchIssueFields = []output.Field[*github.Issue]{
	{Name: "number", Get: func(i *github.Issue) any { return i.GetNumber() }},
	{Name: "title", Get: func(i *github.Issue) any { return i.GetTitle() }},
	{Name: "state", Get: func(i *github.Issue) any { return issueState(i) }},
	{Name: "repository", Get: func(i *github.Issue) any { return repositoryAt(i.GetRepositoryURL()) }},
	{Name: "author", Get: func(i *github.Issue) any { return newSearchUser(i.GetUser()) }},
	{Name: "authorAssociation", Get: func(i *github.Issue) any { return i.GetAuthorAssociation() }},
	{Name: "url", Get: func(i *github.Issue) any { return i.GetHTMLURL() }},
	{Name: "labels", Get: func(i *github.Issue) any {
		labels := list[label]{}
		for _, l := range i.Labels {
			labels = append(labels, label{ID: l.GetNodeID(), Name: l.GetName(), Description: l.GetDescription(), Color: l.GetColor()})
		}
		return labels
	}},
	{Name: "assignees", Get: func(i *github.Issue) any {
		users := list[searchUser]{}
		for _, u := range i.Assignees {
			users = append(users, newSearchUser(u))
		}
		return users
	}},
	{Name: "body", Get: func(i *github.Issue) any { return i.GetBody() }},
	{Name: "commentsCount", Get: func(i *github.Issue) any { return i.GetComments() }},
	{Name: "createdAt", Get: func(i *github.Issue) any { return timestamp(i.GetCreatedAt()) }},
	{Name: "updatedAt", Get: func(i *github.Issue) any { return timestamp(i.GetUpdatedAt()) }},
	{Name: "closedAt", Get: func(i *github.Issue) any { return timestamp(i.GetClosedAt()) }},
	{Name: "isLocked", Get: func(i *github.Issue) any { return i.GetLocked() }},
	{Name: "isPullRequest", Get: func(i *github.Issue) any { return i.IsPullRequest() }},
	{Name: "id", Get: func(i *github.Issue) any { return i.GetNodeID() }},
}

var searchPRFields = append(slices.Clone(searchIssueFields),
	output.Field[*github.Issue]{Name: "isDraft", Get: func(i *github.Issue) any { return i.GetDraft() }})

var searchIssueColumns = []string{"repository", "number", "state", "title", "labels", "updatedAt"}

// kindColumn tells issues from pull requests in a table that has both.
var kindColumn = output.Field[*github.Issue]{Name: "kind", Table: true, Get: func(i *github.Issue) any {
	if i.IsPullRequest() {
		return "pr"
	}
	return "issue"
}}

// searchIssues searches issues and pull requests. searchType is "" for the
// default search by words.
func (a *app) searchIssues(ctx context.Context, s *search, q searchQuery, searchType string) (found[*github.Issue], error) {
	c, err := a.anyClient(ctx)
	if err != nil {
		return found[*github.Issue]{}, err
	}
	return fetchFound(s.limit, func(page github.ListOptions) (found[*github.Issue], *github.Response, error) {
		r, resp, err := c.Search.Issues(ctx, q.advanced(), &github.SearchOptions{
			Sort: s.sort, Order: s.order, AdvancedSearch: new(true), SearchType: searchType, ListOptions: page,
		})
		if err != nil {
			return found[*github.Issue]{}, resp, err
		}
		return found[*github.Issue]{r.Issues, r.GetTotal(), r.GetIncompleteResults()}, resp, nil
	})
}

func newSearchPRs(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "prs [<query>...]",
		Short: "Search pull requests across GitHub",
		Long: "Search pull requests across GitHub by keywords, qualifiers and flags. Without --sort, the best match comes first.\n\n" +
			"An argument with spaces is one phrase. Put -- before an argument that starts with a hyphen.",
		Example: "  ghm search prs --review-requested @me --state open\n" +
			"  ghm search prs fix crash --repo owner/repo --merged\n" +
			"  ghm search prs --author @me --sort updated --json number,title,repository,state\n" +
			"  ghm search prs --reactions \">100\" --owner my-org\n" +
			"  ghm search prs -- -label:bug is:open",
		Args:        cobra.ArbitraryArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, tableOf(searchPRFields, searchIssueColumns...))
	s := bindSearch(cmd, prFilters, prSwitches)
	s.bindSort(cmd.Flags())
	cmd.MarkFlagsMutuallyExclusive("author", "app")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		q, err := s.query(cmd, args)
		if err != nil {
			return err
		}
		q.add("type:pr")
		if s.web {
			return a.browse(cmd.Context(), s.url(q, "issues"))
		}
		prs, err := a.searchIssues(cmd.Context(), s, q, "")
		if err != nil {
			return err
		}
		prs.report(a.io, s.limit, "pull requests")
		out.Empty = "No pull requests match this search"
		return out.Print(a.io, prs.items)
	}
	return cmd
}

func newSearchIssues(a *app) *cobra.Command {
	var includePRs bool
	var searchType string
	cmd := &cobra.Command{
		Use:   "issues [<query>...]",
		Short: "Search issues across GitHub",
		Long: "Search issues across GitHub by keywords, qualifiers and flags. Without --sort, the best match comes first.\n\n" +
			"An argument with spaces is one phrase. Put -- before an argument that starts with a hyphen.\n\n" +
			"--search-type semantic ranks by meaning and hybrid by meaning and words. They find issues only, return at most " +
			"100 results, and take no --sort, --order or --web.",
		Example: "  ghm search issues \"broken feature\" --repo owner/repo\n" +
			"  ghm search issues --assignee @me --state open\n" +
			"  ghm search issues readme typo --include-prs --owner my-org\n" +
			"  ghm search issues --no-assignee --label bug --json number,title,url\n" +
			"  ghm search issues -- crash -label:bug",
		Args:        cobra.ArbitraryArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	columns := tableOf(searchIssueFields, searchIssueColumns...)
	out := output.BindList(cmd, columns)
	s := bindSearch(cmd, issueFilters, issueSwitches)
	s.bindSort(cmd.Flags())
	cmd.Flags().BoolVar(&includePRs, "include-prs", false, "Include pull requests")
	cmd.Flags().StringVar(&searchType, "search-type", "lexical", "Kind of search: {lexical|semantic|hybrid}")
	cmd.MarkFlagsMutuallyExclusive("author", "app")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		q, err := s.query(cmd, args)
		if err != nil {
			return err
		}
		if err := oneOf("search-type", searchType, []string{"lexical", "semantic", "hybrid"}); err != nil {
			return err
		}
		if searchType == "lexical" {
			searchType = ""
		} else if includePRs || s.web || s.sort != "" || s.order != "" || s.limit > 100 {
			return output.UsageError(fmt.Sprintf("--search-type %s finds at most 100 issues, ranked by relevance", searchType),
				"leave out --include-prs, --web, --sort and --order, and keep --limit to 100 or less")
		}
		what := "issues"
		if includePRs {
			what = "issues and pull requests"
		} else {
			q.add("type:issue")
		}
		if s.web {
			return a.browse(cmd.Context(), s.url(q, "issues"))
		}
		issues, err := a.searchIssues(cmd.Context(), s, q, searchType)
		if err != nil {
			return err
		}
		issues.report(a.io, s.limit, what)
		out.Empty = "No " + what + " match this search"
		if includePRs && !out.JSON() {
			return output.Table(a.io, append([]output.Field[*github.Issue]{kindColumn}, columns...), issues.items, out.Empty)
		}
		return out.Print(a.io, issues.items)
	}
	return cmd
}
