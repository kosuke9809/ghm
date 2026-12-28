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
	"sync"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

// failedCheck is a check that failed or was cancelled, and what its log says.
type failedCheck struct {
	ciCheck
	// jobID is 0 for a check that is not a GitHub Actions job.
	jobID int64
	steps stepNames
	log   []string
	// note says why log is empty, or not the job's log.
	note    string
	expired bool
}

type stepNames []string

func (s stepNames) String() string { return strings.Join(s, ", ") }

var failedCheckFields = []output.Field[failedCheck]{
	{Name: "name", Table: true, Get: func(f failedCheck) any { return f.Name }},
	{Name: "state", Table: true, Get: func(f failedCheck) any { return f.State }},
	{Name: "workflow", Table: true, Get: func(f failedCheck) any { return f.Workflow }},
	{Name: "failed_steps", Table: true, Get: func(f failedCheck) any { return f.steps }},
	{Name: "details_url", Table: true, Get: func(f failedCheck) any { return f.Link }},
	{Name: "job_id", Get: func(f failedCheck) any {
		if f.jobID == 0 {
			return nil
		}
		return f.jobID
	}},
	{Name: "note", Table: true, Get: func(f failedCheck) any { return f.note }},
	{Name: "log", Get: func(f failedCheck) any { return strings.Join(f.log, "\n") }},
}

func newCILogs(a *app) *cobra.Command {
	var full bool
	cmd := &cobra.Command{
		Use:   "logs [<number> | <url> | <branch>]",
		Short: "Show why the CI checks of a pull request failed",
		Long: "For each failed or cancelled check of a pull request's head commit, show the part of the log that says why: " +
			"in the failed steps, the errors and the tests, panics and packages that go reports, or else the end of the log, " +
			"in at most 50 lines. --full shows the whole log of each failed job instead. Without an argument, use the pull " +
			"request whose head is the current branch.\n\n" +
			"Only GitHub Actions jobs have a log that ghm can read. Any other failed check is listed with its details_url.\n\n" +
			"Exits 0 when it showed the failed checks, or none failed; 10 when none failed so far but some are still pending; " +
			"and 5 when every log it looked for has expired.\n\n`ghm ci status` is the command whose exit code says whether CI passed.",
		Example: "  ghm ci logs\n" +
			"  ghm ci logs 123 --full\n" +
			"  ghm ci logs 123 --json name,failed_steps,log\n" +
			"  ghm ci logs --json --jq '.[] | select(.name == \"test\") | .log'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, failedCheckFields)
	cmd.Flags().BoolVar(&full, "full", false, "Show the whole log of each failed job")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		contexts, err := t.checkContexts(ctx)
		if err != nil {
			return err
		}
		checks := ciChecks(contexts, false)
		lines := maxExcerpt
		if full {
			lines = wholeLog
		}
		failed, err := a.failedChecks(ctx, t.client, checks, lines)
		if err != nil {
			return err
		}
		if out.JSON() {
			err = out.Print(a.io, failed)
		} else {
			a.printFailedChecks(failed, countBuckets(checks)["pending"])
		}
		switch {
		case err != nil:
			return err
		case len(failed) == 0:
			return ciOutcome(checks)
		}
		return logsOutcome(failed)
	}
	return cmd
}

func (a *app) printFailedChecks(failed []failedCheck, pending int) {
	for _, f := range failed {
		fmt.Fprintln(a.io.Out, "--")
		output.PrintFields(a.io.Out, failedCheckFields, f)
		if len(f.log) > 0 {
			fmt.Fprintf(a.io.Out, "\n%s\n", strings.Join(f.log, "\n"))
		}
	}
	switch {
	case len(failed) > 0 && pending > 0:
		fmt.Fprintf(a.io.Out, "--\nchecks still pending: %d\n", pending)
	case len(failed) == 0 && pending == 0:
		fmt.Fprintln(a.io.Out, "no failed checks")
	}
}

func logsOutcome(failed []failedCheck) error {
	shown := slices.ContainsFunc(failed, func(f failedCheck) bool { return len(f.log) > 0 })
	expired := slices.ContainsFunc(failed, func(f failedCheck) bool { return f.expired })
	if shown || !expired {
		return nil
	}
	return &output.Error{Code: output.NotFound, Kind: "log_expired", Message: "the logs of the failed jobs have expired",
		Hint: "run the failed jobs again, for example by pushing a commit"}
}

// wholeLog in place of a number of lines asks for a log without extraction.
const wholeLog = 0

// failedChecks reads the log of every failed or cancelled check in checks: at
// most lines lines that say why it failed, or the wholeLog.
func (a *app) failedChecks(ctx context.Context, c *github.Client, checks []ciCheck, lines int) ([]failedCheck, error) {
	checks = slices.DeleteFunc(slices.Clone(checks), func(c ciCheck) bool { return c.Bucket != "fail" && c.Bucket != "cancel" })
	return parallel(ctx, checks, func(ctx context.Context, check ciCheck) (failedCheck, error) {
		return a.readFailure(ctx, c, check, lines)
	})
}

// jobLink is the details URL of a GitHub Actions job. Its repository can have
// another name than the pull request's when that was renamed.
var jobLink = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+)/actions/runs/\d+/job/(\d+)`)

func (a *app) readFailure(ctx context.Context, c *github.Client, check ciCheck, limit int) (failedCheck, error) {
	f := failedCheck{ciCheck: check, steps: stepNames{}}
	link := jobLink.FindStringSubmatch(check.Link)
	if link == nil {
		f.note = "not a GitHub Actions job; its log is on the external service at details_url"
		return f, nil
	}
	owner, repo := link[1], link[2]
	id, err := strconv.ParseInt(link[3], 10, 64)
	if err != nil {
		return f, err
	}
	f.jobID = id
	job, _, err := c.Actions.GetWorkflowJobByID(ctx, owner, repo, id)
	if err != nil {
		return f, err
	}
	failedSteps := failedStepsOf(job)
	f.steps = namesOf(failedSteps)

	raw, err := ghclient.JobLog(ctx, c, a.cfg.LogHost, owner, repo, id)
	switch {
	case isStatus(err, http.StatusGone):
		f.expired, f.note = true, "the log has expired"
		return f, nil
	case errors.Is(err, ghclient.ErrNoLog), isStatus(err, http.StatusNotFound):
		f.log, err = annotations(ctx, c, owner, repo, id)
		f.note = ghclient.ErrNoLog.Error()
		if len(f.log) > 0 {
			f.note += "; these are its annotations"
		}
		return f, err
	case errors.Is(err, ghclient.ErrLogTooLarge):
		f.note = err.Error() + "; see details_url"
		return f, nil
	case err != nil:
		return f, err
	}
	lines := parseLog(raw)
	switch {
	case limit == wholeLog:
		f.log = textOf(lines)
		return f, nil
	case len(failedSteps) == 0:
		f.log = excerpt(textOf(lines), limit)
	}
	parts := failedParts(lines, failedSteps)
	for _, part := range parts {
		f.log = append(f.log, excerpt(part, max(limit/len(parts), 1))...)
	}
	return f, nil
}

func failedStepsOf(job *github.WorkflowJob) []*github.TaskStep {
	return slices.DeleteFunc(slices.Clone(job.Steps), func(s *github.TaskStep) bool {
		return !slices.Contains([]string{"failure", "timed_out", "cancelled"}, s.GetConclusion())
	})
}

func namesOf(steps []*github.TaskStep) stepNames {
	names := stepNames{}
	for _, s := range steps {
		names = append(names, s.GetName())
	}
	return names
}

// annotations are the failures GitHub notes on a job. They are all there is
// when the job failed before it ran a step.
func annotations(ctx context.Context, c *github.Client, owner, repo string, id int64) ([]string, error) {
	found, _, err := c.Checks.ListCheckRunAnnotations(ctx, owner, repo, id, &github.ListOptions{PerPage: maxExcerpt})
	var messages []string
	for _, n := range found {
		if n.GetAnnotationLevel() == "failure" {
			messages = append(messages, strings.Split(n.GetMessage(), "\n")...)
		}
	}
	return clip(fit(messages, maxExcerpt)), err
}

// parallel calls f for a few items at a time, and returns what it returned in
// the order of items, or the first error.
func parallel[T, U any](ctx context.Context, items []T, f func(context.Context, T) (U, error)) ([]U, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	out := make([]U, len(items))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, item := range items {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			got, err := f(ctx, item)
			if err != nil {
				cancel(err)
			}
			out[i] = got
		})
	}
	wg.Wait()
	return out, context.Cause(ctx)
}
