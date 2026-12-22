package commands

import (
	"cmp"
	"context"
	"fmt"
	"iter"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// namedRun is a run with the name of its workflow, which is not always the
// run's own name.
type namedRun struct {
	*github.WorkflowRun
	workflow string
}

// runFields have the names and values that gh run list prints.
var runFields = tableOf([]output.Field[namedRun]{
	{Name: "name", Get: func(r namedRun) any { return r.GetName() }},
	{Name: "displayTitle", Get: func(r namedRun) any { return r.GetDisplayTitle() }},
	{Name: "headBranch", Get: func(r namedRun) any { return r.GetHeadBranch() }},
	{Name: "headSha", Get: func(r namedRun) any { return r.GetHeadSHA() }},
	{Name: "createdAt", Get: func(r namedRun) any { return r.GetCreatedAt().Time }},
	{Name: "updatedAt", Get: func(r namedRun) any { return r.GetUpdatedAt().Time }},
	{Name: "startedAt", Get: func(r namedRun) any { return r.GetRunStartedAt().Time }},
	{Name: "attempt", Get: func(r namedRun) any { return r.GetRunAttempt() }},
	{Name: "status", Get: func(r namedRun) any { return r.GetStatus() }},
	{Name: "conclusion", Get: func(r namedRun) any { return r.GetConclusion() }},
	{Name: "event", Spare: true, Get: func(r namedRun) any { return r.GetEvent() }},
	{Name: "number", Get: func(r namedRun) any { return r.GetRunNumber() }},
	{Name: "databaseId", Get: func(r namedRun) any { return r.GetID() }},
	{Name: "workflowDatabaseId", Get: func(r namedRun) any { return r.GetWorkflowID() }},
	{Name: "workflowName", Get: func(r namedRun) any { return r.workflow }},
	{Name: "url", Get: func(r namedRun) any { return r.GetHTMLURL() }},
}, "databaseId", "status", "conclusion", "workflowName", "displayTitle", "headBranch", "event")

// runStatuses are what --status takes. GitHub answers any other with no runs.
var runStatuses = []string{"queued", "completed", "in_progress", "requested", "waiting", "pending", "action_required", "cancelled",
	"failure", "neutral", "skipped", "stale", "startup_failure", "success", "timed_out"}

func newRunList(a *app) *cobra.Command {
	var limit int
	var workflow string
	filter := &github.ListWorkflowRunsOptions{ExcludePullRequests: true}
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List GitHub Actions runs, newest first",
		Long:    "List the GitHub Actions runs of a repository, newest first. For the checks of a pull request, use `ghm ci status`.",
		Example: "  ghm run list\n" +
			"  ghm run list --branch my-branch --status failure\n" +
			"  ghm run list --workflow check.yml --limit 5 --json databaseId,status,conclusion",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, runFields)
	flags := cmd.Flags()
	flags.IntVarP(&limit, "limit", "L", 20, "Maximum number of runs")
	flags.StringVarP(&workflow, "workflow", "w", "", "Filter by workflow: its `name`, file name or ID")
	flags.StringVarP(&filter.Branch, "branch", "b", "", "Filter by `branch`")
	flags.StringVarP(&filter.HeadSHA, "commit", "c", "", "Filter by the `SHA` of the commit")
	flags.StringVarP(&filter.Event, "event", "e", "", "Filter by the `event` that started the run")
	flags.StringVarP(&filter.Status, "status", "s", "", "Filter by status: "+strings.Join(runStatuses, ", "))
	flags.StringVarP(&filter.Actor, "user", "u", "", "Filter by the `user` who started the run")
	flags.StringVar(&filter.Created, "created", "", "Filter by the `date` the run was created, such as >=2026-01-31")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if limit < 1 {
			return output.UsageError(fmt.Sprintf("invalid --limit %d", limit), "use a number of 1 or more")
		}
		if filter.Status != "" && !slices.Contains(runStatuses, filter.Status) {
			return output.UsageError(fmt.Sprintf("invalid --status %q", filter.Status), "use one of "+strings.Join(runStatuses, ", "))
		}
		ctx := cmd.Context()
		base, c, err := a.baseClient(ctx, repo.Repo{})
		if err != nil {
			return err
		}
		filter.PerPage = min(limit, 100)
		all := c.Actions.ListRepositoryWorkflowRunsIter(ctx, base.Owner, base.Name, filter)
		if workflow != "" {
			w, err := findWorkflow(ctx, c, base, workflow)
			if err != nil {
				return err
			}
			all = c.Actions.ListWorkflowRunsByIDIter(ctx, base.Owner, base.Name, w.GetID(), filter)
		}
		runs, err := firstOf(all, limit)
		if err != nil {
			return err
		}
		named, err := withWorkflows(ctx, c, base, runs)
		if err != nil {
			return err
		}
		out.Empty = fmt.Sprintf("No runs in %s", base)
		if *filter != (github.ListWorkflowRunsOptions{ExcludePullRequests: true, ListOptions: filter.ListOptions}) || workflow != "" {
			out.Empty += " match these filters"
		}
		return out.Print(a.io, named)
	}
	return cmd
}

// firstOf are the first n items of all, or all of them.
func firstOf[T any](all iter.Seq2[T, error], n int) ([]T, error) {
	var items []T
	for item, err := range all {
		if err != nil {
			return nil, err
		}
		if items = append(items, item); len(items) == n {
			break
		}
	}
	return items, nil
}

// findWorkflow is base's one workflow that selector names: by its name, its ID,
// or its file, with the directory or without. As in gh, an active workflow wins
// over disabled ones of the same name.
func findWorkflow(ctx context.Context, c *github.Client, base repo.Repo, selector string) (*github.Workflow, error) {
	var found, active []*github.Workflow
	for w, err := range c.Actions.ListWorkflowsIter(ctx, base.Owner, base.Name, &github.ListOptions{PerPage: 100}) {
		if err != nil {
			return nil, err
		}
		names := []string{path.Base(w.GetPath()), w.GetPath(), strconv.FormatInt(w.GetID(), 10)}
		if slices.Contains(names, selector) || strings.EqualFold(w.GetName(), selector) {
			found = append(found, w)
			if w.GetState() == "active" {
				active = append(active, w)
			}
		}
	}
	if len(active) == 1 {
		found = active
	}
	switch len(found) {
	case 0:
		return nil, &output.Error{Code: output.NotFound, Kind: "not_found", Message: fmt.Sprintf("%s has no workflow %q", base, selector),
			Hint: "pass the workflow's name, or the name of its file, such as check.yml"}
	case 1:
		return found[0], nil
	}
	files := make([]string, len(found))
	for i, w := range found {
		files[i] = strconv.Quote(path.Base(w.GetPath()))
	}
	return nil, output.UsageError(fmt.Sprintf("%d workflows are named %q", len(found), selector), "pass the name of the file: "+strings.Join(files, ", "))
}

// withWorkflows adds the names of their workflows to runs. A workflow that an
// organization requires is not in base, and has no name there.
func withWorkflows(ctx context.Context, c *github.Client, base repo.Repo, runs []*github.WorkflowRun) ([]namedRun, error) {
	var ids []int64
	for _, r := range runs {
		if !slices.Contains(ids, r.GetWorkflowID()) {
			ids = append(ids, r.GetWorkflowID())
		}
	}
	names, err := parallel(ctx, ids, func(ctx context.Context, id int64) (string, error) {
		w, _, err := c.Actions.GetWorkflowByID(ctx, base.Owner, base.Name, id)
		if isStatus(err, http.StatusNotFound) {
			return "", nil
		}
		return w.GetName(), err
	})
	if err != nil {
		return nil, err
	}
	named := make([]namedRun, len(runs))
	for i, r := range runs {
		named[i] = namedRun{r, names[slices.Index(ids, r.GetWorkflowID())]}
	}
	return named, nil
}

// viewedRun is what run view shows.
type viewedRun struct {
	namedRun
	jobs []*github.WorkflowJob
}

var viewedRunFields = append(fieldsOf(runFields, func(r viewedRun) namedRun { return r.namedRun }),
	output.Field[viewedRun]{Name: "jobs", Get: func(r viewedRun) any { return jobsJSON(r.jobs) }})

// jobsJSON are jobs as gh run view prints them.
func jobsJSON(jobs []*github.WorkflowJob) []map[string]any {
	out := []map[string]any{}
	for _, j := range jobs {
		steps := []map[string]any{}
		for _, s := range j.Steps {
			steps = append(steps, map[string]any{"name": s.GetName(), "status": s.GetStatus(), "conclusion": s.GetConclusion(),
				"number": s.GetNumber(), "startedAt": s.GetStartedAt().Time, "completedAt": s.GetCompletedAt().Time})
		}
		out = append(out, map[string]any{"databaseId": j.GetID(), "status": j.GetStatus(), "conclusion": j.GetConclusion(), "name": j.GetName(),
			"steps": steps, "startedAt": j.GetStartedAt().Time, "completedAt": j.GetCompletedAt().Time, "url": j.GetHTMLURL()})
	}
	return out
}

func newRunView(a *app) *cobra.Command {
	var job int64
	var log, logFailed bool
	cmd := &cobra.Command{
		Use:   "view [<run-id>] [--job <job-id>]",
		Short: "Show a GitHub Actions run, its jobs and their logs",
		Long: "Show a GitHub Actions run and its jobs, or with --job, the run of that job and the job alone.\n\n" +
			"--log-failed shows the whole log of each failed or cancelled job, and --log that of every finished job. For only the part that " +
			"says why a job failed, use `ghm ci logs`.\n\n" +
			"Exits 0 however the run ended. With --log-failed or --log, also exits 10 when there is no such job yet but the run has not " +
			"finished, and 5 when every log has expired.",
		Example: "  ghm run view 12345\n" +
			"  ghm run view 12345 --log-failed\n" +
			"  ghm run view --job 67890 --log\n" +
			"  ghm run view 12345 --json status,conclusion,jobs",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, viewedRunFields)
	cmd.Flags().Int64VarP(&job, "job", "j", 0, "Show only the job with this `ID`")
	cmd.Flags().BoolVar(&log, "log", false, "Show the whole log of each finished job")
	cmd.Flags().BoolVar(&logFailed, "log-failed", false, "Show the whole log of each failed job")
	cmd.MarkFlagsMutuallyExclusive("log", "log-failed")
	cmd.MarkFlagsMutuallyExclusive("log", "json")
	cmd.MarkFlagsMutuallyExclusive("log-failed", "json")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		r, err := a.viewedRun(ctx, optionalArg(args), job)
		if err != nil {
			return err
		}
		if log || logFailed {
			return a.printJobLogs(ctx, r, logFailed)
		}
		named, err := withWorkflows(ctx, r.client, r.base, []*github.WorkflowRun{r.WorkflowRun})
		if err != nil {
			return err
		}
		if err := out.Print(a.io, viewedRun{named[0], r.jobs}); err != nil || out.JSON() {
			return err
		}
		fmt.Fprintf(a.io.Out, "url:\t%s\n", r.GetHTMLURL())
		for _, j := range r.jobs {
			fmt.Fprintf(a.io.Out, "job:\t%d\t%s\t%s", j.GetID(), cmp.Or(j.GetConclusion(), j.GetStatus()), j.GetName())
			if failed := failedStepsOf(j); len(failed) > 0 {
				fmt.Fprintf(a.io.Out, "\tfailed at %s", namesOf(failed))
			}
			fmt.Fprintln(a.io.Out)
		}
		return nil
	}
	return cmd
}

// viewedRun reads the run whose ID is arg, or with job, that of the job, which
// is then its only one.
func (a *app) viewedRun(ctx context.Context, arg string, job int64) (workflowRun, error) {
	switch {
	case job == 0 && arg == "":
		return workflowRun{}, output.UsageError("no run ID", "find one with `ghm run list`")
	case job == 0:
		return a.workflowRun(ctx, arg)
	}
	base, c, err := a.baseClient(ctx, repo.Repo{})
	if err != nil {
		return workflowRun{}, err
	}
	j, _, err := c.Actions.GetWorkflowJobByID(ctx, base.Owner, base.Name, job)
	if err != nil {
		return workflowRun{}, err
	}
	if id := strconv.FormatInt(j.GetRunID(), 10); arg != "" && arg != id {
		return workflowRun{}, output.UsageError(fmt.Sprintf("job %d belongs to run %s, not %s", job, id, arg), "leave out the run ID")
	}
	r := workflowRun{base: base, client: c, jobs: []*github.WorkflowJob{j}}
	r.WorkflowRun, _, err = c.Actions.GetWorkflowRunByID(ctx, base.Owner, base.Name, j.GetRunID())
	return r, err
}

// printJobLogs prints the whole logs of r's finished jobs, or only of those
// that failed.
func (a *app) printJobLogs(ctx context.Context, r workflowRun, onlyFailed bool) error {
	jobs := r.jobChecks()
	finished := slices.DeleteFunc(slices.Clone(jobs), func(c ciCheck) bool {
		return c.Bucket == "pending" || c.Bucket == "skipping" || (onlyFailed && c.Bucket == "pass")
	})
	logs, err := parallel(ctx, finished, func(ctx context.Context, c ciCheck) (failedCheck, error) {
		return a.readFailure(ctx, r.client, c, wholeLog)
	})
	if err != nil {
		return err
	}
	if len(logs) > 0 {
		a.printFailedChecks(logs, countBuckets(jobs)["pending"])
		return logsOutcome(logs)
	}
	if r.GetStatus() != "completed" {
		return &output.Error{Code: output.Pending, Kind: "pending", Message: fmt.Sprintf("run %d has not finished, and no job has a log to show yet", r.GetID()),
			Hint: "run the same command again once the run has finished"}
	}
	if onlyFailed {
		fmt.Fprintln(a.io.Out, "no failed jobs")
	} else {
		fmt.Fprintln(a.io.Out, "no jobs")
	}
	return nil
}
