package commands

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// createdIssue is what issue create prints: the issue, whether it existed
// already, and which labels could not be added to it.
type createdIssue struct {
	issue
	existing bool
	warnings []warning
}

var issueCreateFields = slices.Concat(fieldsOf(issueWriteFields, func(c createdIssue) issue { return c.issue }),
	[]output.Field[createdIssue]{
		{Name: "existing", Get: func(c createdIssue) any { return c.existing }},
		{Name: "warnings", Get: func(c createdIssue) any { return c.warnings }},
	})

// myIssuesQuery is in GraphQL because the REST list lacks a new issue for some
// seconds.
const myIssuesQuery = `query($owner:String!,$repo:String!,$login:String!){repository(owner:$owner,name:$repo){` +
	`issues(first:100,states:OPEN,filterBy:{createdBy:$login},orderBy:{field:CREATED_AT,direction:DESC}){nodes{` + issueSelection + `}}}}`

func newIssueCreate(a *app) *cobra.Command {
	var title string
	var labels []string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an issue, or return your open one with the same text",
		Long: "Create an issue and print its URL.\n\n" +
			"When one of your 100 newest open issues in the repository has the same title and body, it is returned with " +
			"existing: true instead, with the labels it lacks added, so running the command again makes no second issue. " +
			"When GitHub's answer is lost, ghm looks for the issue before it calls that a failure.\n\n" +
			"Without --title, ask for it at the terminal. Without permission to set labels, GitHub drops them, which is a " +
			"warning, not a failure.\n\n" +
			"Exits 5, before it writes, for a label the repository lacks.",
		Example: "  ghm issue create --title \"Crash on start\" --body-file report.md --label bug\n" +
			"  git log -1 --format=%B | ghm issue create --title \"Follow-up\" --body-file -\n" +
			"  ghm issue create --title \"Crash on start\" --json number,url,existing\n" +
			"  ghm issue create --title \"Crash on start\" --dry-run",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, issueCreateFields)
	cmd.Flags().StringVarP(&title, "title", "t", "", "Title for the issue")
	bodyText := bindBody(cmd, "Body for the issue")
	cmd.Flags().StringSliceVarP(&labels, "label", "l", nil, "Add labels by `name`")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		body, _, err := a.flagBody(cmd, bodyText)
		if err != nil {
			return err
		}
		if !cmd.Flags().Changed("title") {
			if !a.io.Interactive {
				return output.UsageError("--title is required when stdin is not a terminal", "pass --title")
			}
			title = a.askLine("Title: ")
		}
		if strings.TrimSpace(title) == "" {
			return output.UsageError("the title is empty", "pass --title")
		}
		created, err := a.createIssue(cmd.Context(), title, body, labels)
		if err != nil {
			return err
		}
		for _, w := range created.warnings {
			fmt.Fprintf(a.io.Err, "warning: could not add %s: %s\n", w.Step, w.Error)
		}
		if a.dryRun {
			return nil
		}
		if out.JSON() {
			return out.Print(a.io, created)
		}
		fmt.Fprintln(a.io.Out, created.URL)
		return nil
	}
	return cmd
}

func (a *app) createIssue(ctx context.Context, title, body string, labels []string) (createdIssue, error) {
	base, c, err := a.baseClient(ctx, repo.Repo{})
	if err != nil {
		return createdIssue{}, err
	}
	a.log.Repo = base.String()
	labels = union(nil, labels)
	if err := checkLabels(ctx, c, base, labels); err != nil {
		return createdIssue{}, err
	}
	me, _, err := c.Users.Get(ctx, "")
	if err != nil {
		return createdIssue{}, err
	}
	find := func() (issue, bool, error) { return findIssue(ctx, c, base, me.GetLogin(), title, body) }
	old, exists, err := find()
	if err != nil {
		return createdIssue{}, err
	}
	if exists {
		a.logIssue(old)
		fmt.Fprintf(a.io.Err, "issue #%d with this title and body already exists: %s\n", old.Number, old.URL)
		return a.addMissingLabels(ctx, c, base, createdIssue{issue: old, existing: true, warnings: []warning{}}, labels), nil
	}

	fields := map[string]any{"title": title, "body": body}
	if len(labels) > 0 {
		fields["labels"] = labels
	}
	var posted github.Issue
	_, err = a.send(ctx, c, request{Method: http.MethodPost, Path: "repos/" + base.String() + "/issues", Body: fields}, &posted)
	if a.dryRun {
		return createdIssue{}, err
	}
	made := issueOf(&posted)
	if err != nil {
		if !transient(err) {
			return createdIssue{}, err
		}
		if made, exists = a.findSoon(ctx, find); !exists {
			fmt.Fprintln(a.io.Err, "GitHub did not say whether it created the issue; run the same command again, which makes no second one")
			return createdIssue{}, err
		}
	}
	a.logIssue(made)
	created := createdIssue{issue: made, warnings: []warning{}}
	if dropped := without(labels, labelNames(made)); len(dropped) > 0 {
		created.warnings = append(created.warnings, warning{"label", "GitHub dropped " + strings.Join(dropped, ", ") + ", as it does without permission to set labels"})
	}
	return created, nil
}

func (a *app) addMissingLabels(ctx context.Context, c *github.Client, base repo.Repo, i createdIssue, labels []string) createdIssue {
	missing := without(labels, labelNames(i.issue))
	if len(missing) == 0 {
		return i
	}
	var now []*github.Label
	if _, err := a.send(ctx, c, request{Method: http.MethodPost, Path: fmt.Sprintf("repos/%s/issues/%d/labels", base, i.Number),
		Body: map[string]any{"labels": missing}}, &now); err != nil {
		i.warnings = append(i.warnings, warning{"label", output.Text(err)})
	} else if !a.dryRun {
		i.Labels.Nodes = labelsOf(now)
	}
	return i
}

// findIssue finds the newest open issue of login with title and body.
func findIssue(ctx context.Context, c *github.Client, base repo.Repo, login, title, body string) (issue, bool, error) {
	var data struct {
		Repository struct{ Issues connection[issue] }
	}
	vars := map[string]any{"owner": base.Owner, "repo": base.Name, "login": login}
	if err := ghclient.GraphQL(ctx, c, myIssuesQuery, vars, &data); err != nil {
		return issue{}, false, err
	}
	for _, i := range data.Repository.Issues.Nodes {
		if i.Title == strings.TrimSpace(title) && sameText(i.Body, body) {
			return i, true, nil
		}
	}
	return issue{}, false, nil
}

// findSoon looks for an issue whose creation GitHub did not answer, for as long
// as GitHub may still be at it.
func (a *app) findSoon(ctx context.Context, find func() (issue, bool, error)) (issue, bool) {
	for _, wait := range []time.Duration{0, time.Second, 2 * time.Second, 4 * time.Second} {
		if err := a.cfg.Clock.Sleep(ctx, wait); err != nil {
			break
		}
		if i, ok, err := find(); err == nil && ok {
			return i, true
		}
	}
	return issue{}, false
}

// issueOf is i, as the REST API answers a write, with the fields that
// issueWriteFields print.
func issueOf(i *github.Issue) issue {
	return issue{Number: i.GetNumber(), URL: i.GetHTMLURL(), Title: i.GetTitle(), State: strings.ToUpper(i.GetState()),
		StateReason: strings.ToUpper(i.GetStateReason()), Labels: connection[label]{Nodes: labelsOf(i.Labels)}}
}

func labelsOf(labels []*github.Label) []label {
	out := make([]label, len(labels))
	for n, l := range labels {
		out[n] = label{ID: l.GetNodeID(), Name: l.GetName(), Description: l.GetDescription(), Color: l.GetColor()}
	}
	return out
}
