package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/audit"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/issues"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// issueScreenQuery reads the last comments, not the first as issue view does:
// what was just posted, or came in since, is at the end.
const issueScreenQuery = `query($owner:String!,$repo:String!,$number:Int!){viewer{login} repository(owner:$owner,name:$repo){issue(number:$number){` +
	issueSelection + ` comments(last:100){totalCount nodes{author{login} body createdAt viewerDidAuthor isMinimized minimizedReason}}}}}`

func (a *app) canShowIssues(json bool) error {
	switch {
	case json || a.dryRun:
		return output.UsageError("--interactive shows a screen, so --json and --dry-run do not go with it", "leave one of them out")
	case !a.io.Interactive || !a.io.Terminal || !a.io.Redraw:
		return output.UsageError("--interactive needs a terminal that can show a screen", "leave it out for a table, and use `ghm issue view`, `ghm issue comment` and `ghm issue close`")
	}
	return nil
}

func (a *app) showIssues(cmd *cobra.Command, g *issueScreen, list []issue) error {
	state, err := audit.Dir()
	if err != nil {
		return err
	}
	left, err := issues.Screen{
		GitHub: g, Out: output.Raw(a.io.Out), Color: a.io.Color, Now: a.cfg.Clock.Now, Title: g.title(len(list)),
		Drafts: issues.OpenDrafts(filepath.Join(state, "drafts", g.base.Host, g.base.Owner, g.base.Name)),
	}.Run(cmd.Context(), rowsOf(list))
	// A write that was under way has been told to stop, and still gets logged.
	// No other starts, since this is never unlocked.
	g.writing.Lock()
	for _, line := range left {
		fmt.Fprintln(a.io.Out, line)
	}
	a.warnUnlogged(g.unlogged)
	if errors.Is(err, issues.ErrInterrupted) {
		return errInterrupted
	}
	return err
}

// issueScreen is the GitHub of the screen that issue list --interactive shows.
type issueScreen struct {
	app    *app
	client *github.Client
	base   repo.Repo
	filter listFilter
	// writing guards the app's log. unlogged is why a write is not in it.
	writing  sync.Mutex
	unlogged error
}

// title is what a list of n issues is of.
func (g *issueScreen) title(n int) string {
	title := "Issues"
	if s := g.filter.state; s != "all" {
		title = strings.ToUpper(s[:1]) + s[1:] + " issues"
	}
	title += " in " + g.base.String()
	if g.filter.needsSearch() {
		title += " that match the filters"
	}
	if n >= g.filter.limit {
		title += fmt.Sprintf(" (--limit %d)", g.filter.limit)
	}
	return title
}

func (g *issueScreen) List(ctx context.Context) ([]issues.Issue, error) {
	list, err := listIssues(ctx, g.client, g.base, g.filter)
	return rowsOf(list), g.told(err)
}

func (g *issueScreen) Read(ctx context.Context, number int) (issues.Issue, error) {
	var data struct {
		Viewer     login
		Repository struct{ Issue issue }
	}
	vars := map[string]any{"owner": g.base.Owner, "repo": g.base.Name, "number": number}
	if err := ghclient.GraphQL(ctx, g.client, issueScreenQuery, vars, &data); err != nil {
		return issues.Issue{}, g.told(err)
	}
	i := rowOf(data.Repository.Issue)
	i.Viewer = data.Viewer.Login
	for _, c := range data.Repository.Issue.Comments.Nodes {
		body := c.Body
		if c.IsMinimized {
			body = "Hidden on GitHub: " + cmp.Or(c.MinimizedReason, "no reason given")
		}
		i.Comments = append(i.Comments, issues.Comment{Author: c.Author.Login, Mine: c.ViewerDidAuthor, CreatedAt: parseTime(c.CreatedAt), Body: body})
	}
	return i, nil
}

func (g *issueScreen) Comment(ctx context.Context, number int, body string) error {
	return g.write(ctx, number, "comment", request{Method: http.MethodPost, Path: g.path(number) + "/comments", Body: map[string]any{"body": body}})
}

func (g *issueScreen) Close(ctx context.Context, number int, reason string) error {
	return g.write(ctx, number, "close", request{Method: http.MethodPatch, Path: g.path(number),
		Body: map[string]any{"state": "closed", "state_reason": strings.ToLower(reason)}})
}

func (g *issueScreen) Reopen(ctx context.Context, number int) error {
	return g.write(ctx, number, "reopen", request{Method: http.MethodPatch, Path: g.path(number), Body: map[string]any{"state": "open"}})
}

func (g *issueScreen) path(number int) string {
	return fmt.Sprintf("repos/%s/issues/%d", g.base, number)
}

// write sends r, and logs it by itself, since one run of the screen can write
// many times.
func (g *issueScreen) write(ctx context.Context, number int, what string, r request) error {
	g.writing.Lock()
	defer g.writing.Unlock()
	a := g.app
	a.log = audit.Entry{Repo: g.base.String(), Target: fmt.Sprintf("#%d %s", number, what)}
	var answer struct {
		HTMLURL string `json:"html_url"`
	}
	_, err := a.send(ctx, g.client, r, &answer)
	a.log.Result.URL = answer.HTMLURL
	var failure *output.Error
	if err != nil {
		failure = output.Classify(err)
	}
	if a.wrote {
		g.unlogged = cmp.Or(g.unlogged, a.record(failure))
	}
	a.wrote = false
	return g.told(err)
}

// told is err in the words that ghm prints, on one line.
func (g *issueScreen) told(err error) error {
	if err == nil {
		return nil
	}
	e := output.Classify(err)
	if e.Hint == "" {
		return errors.New(e.Message)
	}
	return fmt.Errorf("%s (%s)", e.Message, e.Hint)
}

func rowsOf(list []issue) []issues.Issue {
	rows := make([]issues.Issue, len(list))
	for n, i := range list {
		rows[n] = rowOf(i)
	}
	return rows
}

func rowOf(i issue) issues.Issue {
	row := issues.Issue{Number: i.Number, Title: i.Title, State: i.State, StateReason: i.StateReason, URL: i.URL, Author: i.Author.Login,
		Body: i.Body, CreatedAt: parseTime(i.CreatedAt), UpdatedAt: parseTime(i.UpdatedAt), CommentCount: i.Comments.TotalCount}
	for _, l := range i.Labels.Nodes {
		row.Labels = append(row.Labels, l.Name)
	}
	for _, u := range i.Assignees.Nodes {
		row.Assignees = append(row.Assignees, u.Login)
	}
	return row
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}
