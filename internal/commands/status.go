package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// statusItem is an issue or pull request, with what happened to it when it is
// in the mentions or the repository activity.
type statusItem struct {
	Repository repository `json:"repository"`
	Number     int        `json:"number"`
	Title      string     `json:"title"`
	URL        string     `json:"url"`
	UpdatedAt  string     `json:"updatedAt"`
	// Event is "new issue", "new PR" or "comment".
	Event string `json:"event,omitempty"`
	Body  string `json:"body,omitempty"`
}

type statusReport struct {
	assignedIssues, assignedPRs, reviewRequests, mentions, activity []statusItem
	warnings                                                        []warning
}

var statusFields = []output.Field[statusReport]{
	{Name: "assignedIssues", Get: func(r statusReport) any { return r.assignedIssues }},
	{Name: "assignedPullRequests", Get: func(r statusReport) any { return r.assignedPRs }},
	{Name: "reviewRequests", Get: func(r statusReport) any { return r.reviewRequests }},
	{Name: "mentions", Get: func(r statusReport) any { return r.mentions }},
	{Name: "repositoryActivity", Get: func(r statusReport) any { return r.activity }},
	{Name: "warnings", Get: func(r statusReport) any { return r.warnings }},
}

var statusColumns = []output.Field[statusItem]{
	{Name: "repository", Get: func(i statusItem) any { return i.Repository }},
	{Name: "number", Get: func(i statusItem) any { return i.Number }},
	{Name: "event", Get: func(i statusItem) any { return i.Event }},
	{Name: "title", Get: func(i statusItem) any { return i.Title }},
	{Name: "body", Get: func(i statusItem) any { return i.Body }},
	{Name: "updatedAt", Get: func(i statusItem) any { return i.UpdatedAt }},
}

func newStatus(a *app) *cobra.Command {
	var f statusFilter
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the issues, pull requests and mentions that concern you, across repositories",
		Long: "Show what concerns you on GitHub, across repositories: the open issues and pull requests assigned to you, " +
			"the open pull requests that wait for your review, the comments that mention you, " +
			"and recent activity in the repositories you watch. It needs no git repository.\n\n" +
			"As text, each section shows its first few items. --json has them all.\n\n" +
			"Mentions come from your notifications. GitHub shows those only to a classic or OAuth token with the " +
			"notifications or repo scope, and never to a fine-grained token. Without that, status exits 4 (missing_scope).\n\n" +
			"GitHub leaves the titles of pull requests out of repository activity, so they are empty there.",
		Example: "  ghm status\n" +
			"  ghm status --org my-org\n" +
			"  ghm status --exclude owner/noisy,owner/other\n" +
			"  ghm status --json reviewRequests --jq '.reviewRequests[].url'",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, statusFields)
	cmd.Flags().StringVarP(&f.org, "org", "o", "", "Show only what is in this organization")
	cmd.Flags().StringSliceVarP(&f.exclude, "exclude", "e", nil, "Leave out repositories, in `owner/name` format and separated by commas")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if a.repo != "" {
			return output.UsageError("status covers every repository, so it takes no --repo", "narrow it with --org or --exclude")
		}
		if err := f.normalize(); err != nil {
			return err
		}
		c, err := a.anyClient(cmd.Context())
		if err != nil {
			return err
		}
		r, err := loadStatus(cmd.Context(), c, f)
		if err != nil {
			return err
		}
		for _, w := range r.warnings {
			fmt.Fprintf(a.io.Err, "warning: %s may be incomplete: %s\n", w.Step, w.Error)
		}
		if out.JSON() {
			return out.Print(a.io, r)
		}
		return r.print(a.io)
	}
	return cmd
}

// print shows the sections of gh status in its order, and like gh no more
// than the first items of each.
func (r statusReport) print(io output.IO) error {
	for i, s := range []struct {
		title   string
		items   []statusItem
		limit   int
		columns []string
	}{
		{"Assigned Issues", r.assignedIssues, 5, []string{"repository", "number", "title", "updatedAt"}},
		{"Assigned Pull Requests", r.assignedPRs, 5, []string{"repository", "number", "title", "updatedAt"}},
		{"Review Requests", r.reviewRequests, 5, []string{"repository", "number", "title", "updatedAt"}},
		{"Mentions", r.mentions, 5, []string{"repository", "number", "title", "body"}},
		{"Repository Activity", r.activity, 10, []string{"repository", "number", "event", "title", "body"}},
	} {
		if i > 0 {
			fmt.Fprintln(io.Out)
		}
		fmt.Fprintln(io.Out, s.title)
		if len(s.items) == 0 {
			fmt.Fprintln(io.Out, "Nothing here")
			continue
		}
		shown := s.items[:min(s.limit, len(s.items))]
		if err := output.Table(io, tableOf(statusColumns, s.columns...), shown, ""); err != nil {
			return err
		}
		if more := len(s.items) - len(shown); more > 0 {
			fmt.Fprintf(io.Out, "and %d more, which --json shows\n", more)
		}
	}
	return nil
}

// statusFilter holds the flags of status.
type statusFilter struct {
	org     string
	exclude []string
}

// normalize checks the repositories to leave out and drops their host.
func (f *statusFilter) normalize() error {
	for i, name := range f.exclude {
		r, err := repo.Parse(name)
		if err != nil {
			return fmt.Errorf("--exclude: %w", err)
		}
		f.exclude[i] = r.String()
	}
	return nil
}

// covers reports whether f lets in the repository fullName. GitHub names are
// the same in any case.
func (f statusFilter) covers(fullName string) bool {
	owner, _, _ := strings.Cut(fullName, "/")
	return (f.org == "" || strings.EqualFold(owner, f.org)) &&
		!slices.ContainsFunc(f.exclude, func(name string) bool { return strings.EqualFold(name, fullName) })
}

func (f statusFilter) searchQuery(qualifier string) string {
	q := qualifier + " state:open archived:false sort:updated-desc"
	if f.org != "" {
		q += " org:" + searchValue(f.org)
	}
	for _, name := range f.exclude {
		q += " -repo:" + searchValue(name)
	}
	return q
}

// statusLoader reads the sections of status for the user login.
type statusLoader struct {
	client *github.Client
	filter statusFilter
	login  string
}

func loadStatus(ctx context.Context, c *github.Client, f statusFilter) (statusReport, error) {
	me, _, err := c.Users.Get(ctx, "")
	if err != nil {
		return statusReport{}, err
	}
	l := statusLoader{c, f, me.GetLogin()}

	var searched, mentioned, active statusReport
	var searchErr, mentionErr, activityErr error
	var wg sync.WaitGroup
	wg.Go(func() { searched, searchErr = l.search(ctx) })
	wg.Go(func() { mentioned, mentionErr = l.mentions(ctx) })
	wg.Go(func() { active, activityErr = l.activity(ctx) })
	wg.Wait()

	r := searched
	r.mentions, r.activity = mentioned.mentions, active.activity
	r.warnings = append([]warning{}, slices.Concat(searched.warnings, mentioned.warnings, active.warnings)...)
	return r, cmp.Or(searchErr, mentionErr, activityErr)
}

// warn adds a warning about step unless r has it already, since every
// repository of an organization fails in the same way.
func (r *statusReport) warn(step, message string) {
	if w := (warning{step, message}); !slices.Contains(r.warnings, w) {
		r.warnings = append(r.warnings, w)
	}
}

const (
	maxStatusSearch     = 100
	statusSubjectFields = `number title url updatedAt repository{name nameWithOwner}`
	statusNodes         = `issueCount nodes{__typename ...on Issue{` + statusSubjectFields + `} ...on PullRequest{` + statusSubjectFields + `}}`
	statusQuery         = `query($assigned:String!,$reviews:String!,$first:Int!){` +
		`assigned:search(query:$assigned,type:ISSUE,first:$first){` + statusNodes + `} ` +
		`reviews:search(query:$reviews,type:ISSUE,first:$first){` + statusNodes + `}}`
)

type statusSearch struct {
	IssueCount int
	Nodes      []struct {
		TypeName string `json:"__typename"`
		statusItem
	}
}

// search loads what is assigned to the user and what waits for their review.
// GitHub answers with the rest when it may not show a repository, and so does
// this, with a warning.
func (l statusLoader) search(ctx context.Context) (statusReport, error) {
	r := statusReport{assignedIssues: []statusItem{}, assignedPRs: []statusItem{}, reviewRequests: []statusItem{}}
	req, err := l.client.NewRequest(ctx, http.MethodPost, "graphql", map[string]any{"query": statusQuery, "variables": map[string]any{
		"assigned": l.filter.searchQuery("assignee:@me"), "reviews": l.filter.searchQuery("review-requested:@me"), "first": maxStatusSearch,
	}})
	if err != nil {
		return r, err
	}
	var resp ghclient.GraphQLResponse
	if _, err := l.client.Do(req, &resp); err != nil {
		return r, err
	}
	resp.Errors = slices.DeleteFunc(resp.Errors, func(e ghclient.GraphQLErrorItem) bool {
		if e.Type != "FORBIDDEN" {
			return false
		}
		r.warn("assigned issues, pull requests and review requests", e.Message)
		return true
	})
	var data struct{ Assigned, Reviews statusSearch }
	if err := resp.Decode(&data); err != nil {
		return r, err
	}
	for _, n := range data.Assigned.Nodes {
		switch n.TypeName {
		case "Issue":
			r.assignedIssues = append(r.assignedIssues, n.statusItem)
		case "PullRequest":
			r.assignedPRs = append(r.assignedPRs, n.statusItem)
		}
	}
	for _, n := range data.Reviews.Nodes {
		if n.TypeName != "" {
			r.reviewRequests = append(r.reviewRequests, n.statusItem)
		}
	}
	for _, s := range []struct {
		step  string
		found statusSearch
	}{{"assigned issues and pull requests", data.Assigned}, {"review requests", data.Reviews}} {
		if s.found.IssueCount > maxStatusSearch {
			r.warn(s.step, fmt.Sprintf("these are the %d updated last of %d", maxStatusSearch, s.found.IssueCount))
		}
	}
	return r, nil
}

// mentions loads the comments that mention the user, from the threads whose
// notification says so. The notification only names the latest comment, which
// may be another one, so each is read to see whether the user is in it.
func (l statusLoader) mentions(ctx context.Context) (statusReport, error) {
	r := statusReport{mentions: []statusItem{}}
	threads, err := l.mentionThreads(ctx)
	switch {
	case isStatus(err, http.StatusNotFound):
		r.warn("mentions", "GitHub has no notifications for this credential (404)")
		return r, nil
	case err != nil:
		return r, notificationsError(err)
	}

	type result struct {
		item *statusItem
		err  error
	}
	results := make([]result, len(threads))
	slots := make(chan struct{}, 10)
	var wg sync.WaitGroup
	for i, n := range threads {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i].item, results[i].err = l.mention(ctx, n)
		})
	}
	wg.Wait()
	for _, got := range results {
		switch {
		case isStatus(got.err, http.StatusNotFound): // The comment was deleted.
		case isStatus(got.err, http.StatusForbidden):
			e := output.Classify(got.err)
			forbidden, _ := errors.AsType[*github.ErrorResponse](got.err)
			r.warn("mentions", forbidden.Message+"; "+e.Hint)
		case got.err != nil:
			return r, got.err
		case got.item != nil:
			r.mentions = append(r.mentions, *got.item)
		}
	}
	return r, nil
}

// mentionThreads lists the user's latest 300 notifications, and keeps those
// for a mention.
func (l statusLoader) mentionThreads(ctx context.Context) ([]*github.Notification, error) {
	var threads []*github.Notification
	opts := &github.NotificationListOptions{All: true, Participating: true, ListOptions: github.ListOptions{PerPage: 50}}
	for range 6 {
		page, resp, err := l.client.Activity.ListNotifications(ctx, opts)
		if err != nil {
			return nil, err
		}
		for _, n := range page {
			if n.GetReason() == "mention" && l.filter.covers(n.GetRepository().GetFullName()) {
				threads = append(threads, n)
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return threads, nil
}

// notificationsError says what notifications need when the credential may not
// read them.
func notificationsError(err error) error {
	if !isStatus(err, http.StatusForbidden) {
		return err
	}
	e := output.Classify(err)
	if e.Kind == "missing_scope" {
		e.Hint = "mentions come from notifications, which only a classic or OAuth token with the notifications or repo scope can read; " +
			"a fine-grained token cannot"
	}
	return e
}

// mention returns the latest comment of n, or its issue or pull request when
// it has none, if that text mentions the user. Otherwise it returns nil.
func (l statusLoader) mention(ctx context.Context, n *github.Notification) (*statusItem, error) {
	subject := n.GetSubject()
	url := cmp.Or(subject.GetLatestCommentURL(), subject.GetURL())
	if url == "" {
		return nil, nil
	}
	req, err := l.client.NewRequest(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	var comment struct {
		Body    string
		HTMLURL string `json:"html_url"`
	}
	if _, err := l.client.Do(req, &comment); err != nil {
		return nil, err
	}
	if !hasMention(comment.Body, l.login) {
		return nil, nil
	}
	number, _ := strconv.Atoi(subject.GetURL()[strings.LastIndex(subject.GetURL(), "/")+1:])
	return &statusItem{Repository: repositoryAt(n.GetRepository().GetFullName()), Number: number, Title: subject.GetTitle(),
		URL: comment.HTMLURL, UpdatedAt: n.GetUpdatedAt().UTC().Format(time.RFC3339), Body: comment.Body}, nil
}

// hasMention reports whether text has @login, in any case, and not only as the
// start of a longer login.
func hasMention(text, login string) bool {
	return regexp.MustCompile(`(?i)@` + regexp.QuoteMeta(login) + `(?:[^a-z0-9-]|$)`).MatchString(text)
}

// activity loads the new issues, pull requests and comments among the latest
// 200 events in the repositories the user watches.
func (l statusLoader) activity(ctx context.Context) (statusReport, error) {
	r := statusReport{activity: []statusItem{}}
	opts := &github.ListOptions{PerPage: 100}
	for range 2 {
		page, resp, err := l.client.Activity.ListEventsReceivedByUser(ctx, l.login, false, opts)
		if isStatus(err, http.StatusNotFound) {
			r.warn("repository activity", "GitHub has no events for this credential (404)")
			return r, nil
		}
		if err != nil {
			return r, err
		}
		for _, e := range page {
			if !l.filter.covers(e.GetRepo().GetName()) {
				continue
			}
			item, ok, err := eventItem(e)
			if err != nil {
				return r, err
			}
			if ok {
				r.activity = append(r.activity, item)
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	return r, nil
}

// eventItem is the item for e. ok is false for an event that status leaves
// out, such as a push.
func eventItem(e *github.Event) (item statusItem, ok bool, err error) {
	type subject struct {
		Number  int
		Title   string
		HTMLURL string `json:"html_url"`
	}
	var payload struct {
		Action      string
		Issue       subject
		PullRequest subject `json:"pull_request"`
		Comment     struct {
			Body    string
			HTMLURL string `json:"html_url"`
		}
	}
	if err := json.Unmarshal(e.GetRawPayload(), &payload); err != nil {
		return statusItem{}, false, err
	}
	var about subject
	event := "comment"
	switch e.GetType() {
	case "IssuesEvent":
		event, about, ok = "new issue", payload.Issue, payload.Action == "opened"
	case "PullRequestEvent":
		event, about, ok = "new PR", payload.PullRequest, payload.Action == "opened"
	case "IssueCommentEvent":
		about, ok = payload.Issue, true
	case "PullRequestReviewCommentEvent":
		about, ok = payload.PullRequest, true
	}
	repository := repositoryAt(e.GetRepo().GetName())
	return statusItem{
		Repository: repository, Number: about.Number, Title: about.Title, Event: event, Body: payload.Comment.Body,
		URL:       cmp.Or(payload.Comment.HTMLURL, about.HTMLURL, fmt.Sprintf("https://github.com/%s/pull/%d", repository, about.Number)),
		UpdatedAt: e.GetCreatedAt().UTC().Format(time.RFC3339),
	}, ok, nil
}
