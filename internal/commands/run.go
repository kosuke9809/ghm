package commands

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// newRun has the names that gh gives to what ghm ci does.
func newRun(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "run",
		Short:   "Work with GitHub Actions runs by their ID, as gh run does",
		Example: "  ghm run list --branch my-branch\n  ghm run view 12345 --log-failed\n  ghm run watch 12345\n  ghm run rerun 12345 --failed",
	}
	cmd.AddCommand(newRunList(a), newRunView(a), newRunWatch(a), newRunRerun(a))
	return cmd
}

func newRunRerun(a *app) *cobra.Command {
	var failed bool
	cmd := &cobra.Command{
		Use:   "rerun [<run-id>] --failed",
		Short: "Run the failed jobs of a workflow run again",
		Long:  rerunHelp + "Exits as `ghm ci rerun` does.\n\nWithout a run ID, this is `ghm ci rerun` for the pull request whose head is the current branch.",
		Example: "  ghm run rerun 12345 --failed\n" +
			"  ghm run rerun 12345 --failed --dry-run",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindList(cmd, failedRunFields)
	cmd.Flags().BoolVar(&failed, "failed", false, "Run only failed jobs again, and the jobs that need them (required)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !failed {
			return output.UsageError("ghm reruns only the failed jobs of a run", "pass --failed")
		}
		ctx := cmd.Context()
		if len(args) == 0 {
			return a.rerunPR(ctx, out, "")
		}
		r, err := a.workflowRun(ctx, args[0])
		if err != nil {
			return err
		}
		return a.rerunFailed(ctx, out, r.client, r.base, r.checks(), []*github.WorkflowRun{r.WorkflowRun})
	}
	return cmd
}

// workflowRun is a GitHub Actions run and its jobs.
type workflowRun struct {
	*github.WorkflowRun
	base   repo.Repo
	client *github.Client
	api    *ghclient.Conditional
	jobs   []*github.WorkflowJob
}

// workflowRun reads the run whose ID is arg from the base repository.
func (a *app) workflowRun(ctx context.Context, arg string) (workflowRun, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return workflowRun{}, output.UsageError(fmt.Sprintf("%q is not a run ID", arg), "find one with `ghm run list`")
	}
	base, c, err := a.baseClient(ctx, repo.Repo{})
	if err != nil {
		return workflowRun{}, err
	}
	r := workflowRun{WorkflowRun: &github.WorkflowRun{ID: &id}, base: base, client: c, api: ghclient.NewConditional(c, requestTimeout)}
	return r, r.read(ctx)
}

// read brings r up to date. The run comes first: once it has finished, so have
// all its jobs.
func (r *workflowRun) read(ctx context.Context) error {
	path := fmt.Sprintf("repos/%s/actions/runs/%d", r.base, r.GetID())
	var run github.WorkflowRun
	if err := r.api.Get(ctx, path, &run); err != nil {
		return err
	}
	jobs, err := getPages(ctx, r.api, path+"/jobs", nil, func(p github.Jobs) []*github.WorkflowJob { return p.Jobs })
	if err != nil {
		return err
	}
	r.WorkflowRun, r.jobs = &run, jobs
	return nil
}

// check is r, or a job of it, as ghm ci status shows a check.
func (r workflowRun) check(name, status, conclusion, url string) checkContext {
	c := checkContext{Name: name, Status: strings.ToUpper(status), Conclusion: strings.ToUpper(conclusion), DetailsURL: url}
	c.CheckSuite.WorkflowRun.Event, c.CheckSuite.WorkflowRun.Workflow.Name = r.GetEvent(), r.GetName()
	return c
}

func (r workflowRun) jobChecks() []ciCheck {
	var contexts []checkContext
	for _, j := range r.jobs {
		c := r.check(j.GetName(), j.GetStatus(), j.GetConclusion(), j.GetHTMLURL())
		c.StartedAt, c.CompletedAt = j.GetStartedAt().Time, j.GetCompletedAt().Time
		contexts = append(contexts, c)
	}
	return ciChecks(contexts, false)
}

// checks are the jobs of r, and r itself when it failed without a failed job,
// as with an invalid workflow file.
func (r workflowRun) checks() []ciCheck {
	jobs := r.jobChecks()
	whole := ciChecks([]checkContext{r.check(r.GetName(), r.GetStatus(), r.GetConclusion(), r.GetHTMLURL())}, false)
	if stateOf(whole) == ciFailed && stateOf(jobs) != ciFailed {
		return append(jobs, whole...)
	}
	return jobs
}
