package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// failedRun is a workflow run with its failed jobs, or a failed check that is
// not a job of one.
type failedRun struct {
	// run is nil for a check that is not a job.
	run       *github.WorkflowRun
	workflow  string
	jobs      stepNames
	url       string
	requested bool
	// blocked says why the jobs do not run again.
	blocked *output.Error
}

func (r failedRun) id() *int64 {
	if r.run == nil {
		return nil
	}
	return r.run.ID
}

func (r failedRun) note() string {
	if r.blocked == nil {
		return ""
	}
	return output.Text(r.blocked)
}

var failedRunFields = tableOf([]output.Field[failedRun]{
	{Name: "run_id", Get: func(r failedRun) any { return r.id() }},
	{Name: "workflow", Get: func(r failedRun) any { return r.workflow }},
	{Name: "jobs", Get: func(r failedRun) any { return r.jobs }},
	{Name: "url", Get: func(r failedRun) any { return r.url }},
	{Name: "requested", Get: func(r failedRun) any { return r.requested }},
	{Name: "note", Get: func(r failedRun) any { return r.note() }},
}, "run_id", "workflow", "jobs", "requested", "note")

const rerunHelp = "Ask GitHub to run the failed and cancelled jobs again, together with the jobs that need them. Only GitHub Actions " +
	"can do that: a failed check of another service is listed with the note that it cannot.\n\n" +
	"GitHub takes failed jobs only once their whole run has finished. `ghm ci status` can show a failure before that.\n\n" +
	"Exits 0 when GitHub took every failed job, or none failed; 10 when a run with a failed job, or a check while none " +
	"failed, has not finished; and 9 when GitHub refuses, as for a run from over a month ago, or when only checks of " +
	"other services failed. It does not wait for the jobs. Use `ghm wait ci` for that, not `ghm ci status`: for about a " +
	"second, GitHub leaves the jobs out of the checks."

func newCIRerun(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rerun [<number> | <url> | <branch>]",
		Short: "Run the failed CI jobs of a pull request again",
		Long:  rerunHelp + "\n\nWithout an argument, use the pull request whose head is the current branch.",
		Example: "  ghm ci rerun\n" +
			"  ghm ci rerun 123 --dry-run\n" +
			"  ghm ci rerun 123 --json run_id,jobs,requested\n" +
			"  ghm ci rerun && ghm wait ci --timeout 9m",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindList(cmd, failedRunFields)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return a.rerunPR(cmd.Context(), out, optionalArg(args))
	}
	return cmd
}

func (a *app) rerunPR(ctx context.Context, out *output.List[failedRun], arg string) error {
	w := a.watchHead(arg, 0)
	if err := w.refresh(ctx); err != nil {
		return err
	}
	a.log.Target = "#" + strconv.Itoa(w.target.number)
	return a.rerunFailed(ctx, out, w.target.client, w.target.base, w.seen.checks, w.seen.runs)
}

// rerunFailed asks GitHub to run the failed jobs among checks again, where
// runs are the runs in base that they can belong to.
func (a *app) rerunFailed(ctx context.Context, out *output.List[failedRun], c *github.Client, base repo.Repo, checks []ciCheck, runs []*github.WorkflowRun) error {
	a.log.Repo = base.String()
	failed := failedRuns(checks, runs)
	for i := range failed {
		r := &failed[i]
		if r.blocked != nil {
			continue
		}
		_, err := a.send(ctx, c, request{Method: http.MethodPost, Path: fmt.Sprintf("repos/%s/actions/runs/%d/rerun-failed-jobs", base, r.run.GetID())}, nil)
		if err != nil {
			r.blocked = rerunError(err)
			continue
		}
		r.requested = true
		a.log.Target = strings.TrimSpace(fmt.Sprintf("%s run %d", a.log.Target, r.run.GetID()))
		a.log.Result.URL = r.url
	}
	if !a.dryRun {
		if len(failed) == 0 && !out.JSON() {
			fmt.Fprintln(a.io.Out, "no failed checks")
		} else if err := out.Print(a.io, failed); err != nil {
			return err
		}
	}
	if len(failed) == 0 {
		return ciOutcome(checks)
	}
	return a.rerunOutcome(failed)
}

// rerunOutcome is why a failed job does not run again. A check of another
// service counts only when nothing runs again.
func (a *app) rerunOutcome(failed []failedRun) error {
	requested := slices.ContainsFunc(failed, func(r failedRun) bool { return r.requested })
	for _, r := range failed {
		// What --dry-run prints is the requests, unless there are none.
		ignored := requested && (a.dryRun || r.run == nil)
		if r.blocked != nil && !ignored {
			return r.blocked
		}
	}
	return nil
}

// runLink is the URL of a GitHub Actions run, or of a job in one.
var runLink = regexp.MustCompile(`^https://github\.com/[^/]+/[^/]+/actions/runs/(\d+)`)

// failedRuns groups the failed and cancelled checks by the run they belong to.
// A check's link alone does not prove that, because any service can set it.
func failedRuns(checks []ciCheck, runs []*github.WorkflowRun) []failedRun {
	failed := []failedRun{}
	for _, check := range checks {
		if check.Bucket != "fail" && check.Bucket != "cancel" {
			continue
		}
		var run *github.WorkflowRun
		if link := runLink.FindStringSubmatch(check.Link); link != nil {
			if i := slices.IndexFunc(runs, func(r *github.WorkflowRun) bool { return strconv.FormatInt(r.GetID(), 10) == link[1] }); i >= 0 {
				run = runs[i]
			}
		}
		if i := slices.IndexFunc(failed, func(r failedRun) bool { return run != nil && r.run == run }); i >= 0 {
			failed[i].jobs = append(failed[i].jobs, check.Name)
			continue
		}
		r := failedRun{run: run, workflow: check.Workflow, jobs: stepNames{check.Name}, url: check.Link}
		switch {
		case run == nil:
			r.blocked = &output.Error{Code: output.Unmet, Kind: "not_actions",
				Message: fmt.Sprintf("%s is not a GitHub Actions job, so ghm cannot run it again", check.Name),
				Hint:    "run it again at " + check.Link}
		case run.GetStatus() != "completed":
			r.url = run.GetHTMLURL()
			r.blocked = &output.Error{Code: output.Pending, Kind: "run_in_progress",
				Message: fmt.Sprintf("run %d has not finished, and GitHub runs its failed jobs again only after that", run.GetID()),
				Hint:    fmt.Sprintf("wait for it with `ghm run watch %d`, then run the same command again", run.GetID())}
		default:
			r.url = run.GetHTMLURL()
		}
		failed = append(failed, r)
	}
	return failed
}

// rerunError is err, where GitHub's refusal to run a run again is unlike a
// credential that lacks the permission, though both are a 403. Only the refusal
// talks about the workflow.
func rerunError(err error) *output.Error {
	resp, ok := errors.AsType[*github.ErrorResponse](err)
	if !ok || resp.Response.StatusCode != http.StatusForbidden || !strings.Contains(resp.Message, "workflow") {
		return output.Classify(err)
	}
	return &output.Error{Code: output.Unmet, Kind: "rerun_refused", Message: "GitHub does not run the failed jobs again: " + resp.Message,
		Hint: "push a commit to start a new run"}
}
