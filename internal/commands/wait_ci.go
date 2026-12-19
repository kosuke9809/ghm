package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// checkList prints for a person as its summary, and in JSON as the rows of
// ci status.
type checkList []ciCheck

func (l checkList) String() string { return summary(l) }

func (l checkList) MarshalJSON() ([]byte, error) {
	rows := make([]map[string]any, len(l))
	for i, c := range l {
		rows[i] = map[string]any{}
		for _, f := range ciCheckFields {
			rows[i][f.Name] = f.Get(c)
		}
	}
	return json.Marshal(rows)
}

// ciObservation is one look at a pull request's head commit.
type ciObservation struct {
	conflict bool
	checks   checkList
	// running is set while a GitHub Actions run for the commit has not
	// finished. A job that needs another has no check run until then.
	running bool
}

func (o ciObservation) state() ciState {
	state := stateOf(o.checks)
	switch {
	case o.conflict:
		return ciConflict
	case o.running && state != ciFailed:
		return ciPending
	}
	return state
}

type waitCIResult struct {
	number   int
	head     string
	state    ciState
	checks   checkList
	noChecks bool
	elapsed  time.Duration
}

var waitCIFields = tableOf([]output.Field[waitCIResult]{
	{Name: "number", Get: func(r waitCIResult) any { return r.number }},
	{Name: "state", Get: func(r waitCIResult) any { return r.state }},
	{Name: "head_sha", Get: func(r waitCIResult) any { return r.head }},
	{Name: "checks", Get: func(r waitCIResult) any { return r.checks }},
	{Name: "no_checks", Get: func(r waitCIResult) any { return r.noChecks }},
	{Name: "elapsed_seconds", Get: func(r waitCIResult) any { return int(r.elapsed.Seconds()) }},
}, "state", "head_sha", "checks")

func newWaitCI(a *app) *cobra.Command {
	var timeout, grace time.Duration
	var required bool
	cmd := &cobra.Command{
		Use:   "ci [<number> | <url> | <branch>] --timeout <duration>",
		Short: "Wait for the CI checks of a pull request to finish",
		Long: "Wait until the checks of a pull request's head commit have finished, and say how they ended. Without an " +
			"argument, use the pull request whose head is the current branch. A push while waiting moves the wait to " +
			"the new head commit.\n\n" +
			"Exits 0 when every check passed or was skipped, or no check appeared within --grace (no_checks is true " +
			"then); 8 as soon as one failed or was cancelled; 9 when the pull request has conflicts, for which GitHub " +
			"starts no CI; and 124 at --timeout, with the state so far on stdout. After 124, run the same command again.",
		Example: "  ghm wait ci --timeout 9m\n" +
			"  ghm wait ci 123 --timeout 9m --required\n" +
			"  ghm wait ci my-branch --timeout 90s --json state,head_sha,checks\n" +
			"  ghm wait ci --timeout 9m --json checks --jq '.checks[] | select(.bucket == \"fail\") | .link'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, waitCIFields)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Give up after this `duration`, such as 90s or 9m (required)")
	cmd.Flags().DurationVar(&grace, "grace", 30*time.Second, "How long to wait for a first check to appear")
	cmd.Flags().BoolVar(&required, "required", false, "Only judge the checks that branch protection requires")
	_ = cmd.MarkFlagRequired("timeout")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if timeout <= 0 {
			return output.UsageError(fmt.Sprintf("invalid --timeout %s", timeout), "use a duration of more than 0, such as 9m")
		}
		if grace < 0 {
			return output.UsageError(fmt.Sprintf("invalid --grace %s", grace), "use a duration of 0 or more, such as 30s")
		}
		w := &ciWait{app: a, arg: optionalArg(args), grace: grace, requiredOnly: required, started: a.cfg.Clock.Now(), isRequired: map[string]bool{}}
		err := poll(cmd.Context(), a.cfg.Clock, timeout, w.look)
		if err != nil && output.Classify(err).Code != output.Timeout {
			return err
		}
		if err := out.Print(a.io, w.result()); err != nil {
			return err
		}
		if err != nil {
			return err
		}
		return w.outcome()
	}
	return cmd
}

// ciWait is one run of wait ci.
type ciWait struct {
	*app
	arg          string
	grace        time.Duration
	requiredOnly bool
	started      time.Time

	target prTarget
	api    *ghclient.Conditional
	// pushed is where the current branch was last pushed. It is zero once
	// GitHub has shown that commit as the pull request's head.
	pushed pushedHead
	base   string
	// head is the commit waited for, and giveUp when to stop waiting for its
	// first check.
	head     string
	giveUp   time.Time
	seen     ciObservation
	noChecks bool
	// isRequired is, by checkContext.key, what GitHub said of each check.
	isRequired map[string]bool
	shown      string
}

func (w *ciWait) look(ctx context.Context) (done bool, again time.Duration, err error) {
	if w.target.client == nil {
		if err := w.resolve(ctx); err != nil {
			return false, 0, err
		}
	}
	var pr github.PullRequest
	if err := w.api.Get(ctx, fmt.Sprintf("repos/%s/pulls/%d", w.target.base, w.target.number), &pr); err != nil {
		return false, 0, err
	}
	w.base = pr.GetBase().GetRef()
	if w.follow(pr.GetHead()) {
		seen, err := w.observe(ctx, &pr)
		if err != nil {
			return false, 0, err
		}
		w.seen = seen
	}
	state := w.seen.state()
	w.progress(state)
	if state != ciNone {
		return state != ciPending, 0, nil
	}
	left := w.giveUp.Sub(w.cfg.Clock.Now())
	w.noChecks = left <= 0
	return w.noChecks, left, nil
}

func (w *ciWait) resolve(ctx context.Context) error {
	t, err := w.resolvePR(ctx, w.arg)
	if err != nil {
		return err
	}
	w.target, w.api = t, ghclient.NewConditional(t.client, requestTimeout)
	w.pushed = currentPush(ctx, t.base)
	return nil
}

// follow makes head the commit to wait for, and reports whether it is worth
// looking at. Just after a push, GitHub still shows the commit before it. A
// head other than the pushed one that outlasts the grace is someone else's
// later push.
func (w *ciWait) follow(head *github.PullRequestBranch) bool {
	now, sha := w.cfg.Clock.Now(), head.GetSHA()
	stale := w.pushed.to(head) && sha != w.pushed.sha && now.Before(w.started.Add(w.grace))
	if stale {
		sha = w.pushed.sha
	} else {
		w.pushed = pushedHead{}
	}
	if sha != w.head {
		w.head, w.giveUp, w.seen = sha, now.Add(w.grace), ciObservation{}
	}
	return !stale
}

func (w *ciWait) observe(ctx context.Context, pr *github.PullRequest) (ciObservation, error) {
	repoPath := "repos/" + w.target.base.String()
	commitPath := repoPath + "/commits/" + w.head
	// The runs come first: once they have all finished, every check run exists.
	runs, err := getPages(ctx, w.api, repoPath+"/actions/runs", url.Values{"head_sha": {w.head}},
		func(p github.WorkflowRuns) []*github.WorkflowRun { return p.WorkflowRuns })
	if err != nil {
		return ciObservation{}, err
	}
	hidden := map[int64]bool{}
	for _, r := range runs {
		hidden[r.GetCheckSuiteID()] = isHidden(r)
		if r.GetEvent() != "dynamic" || isHidden(r) {
			continue
		}
		// Its own name is that of the pull request, not of the workflow.
		var workflow github.Workflow
		if err := w.api.Get(ctx, fmt.Sprintf("%s/actions/workflows/%d", repoPath, r.GetWorkflowID()), &workflow); err != nil {
			return ciObservation{}, err
		}
		r.Name = workflow.Name
	}
	checkRuns, err := getPages(ctx, w.api, commitPath+"/check-runs", nil,
		func(p github.ListCheckRunsResults) []*github.CheckRun { return p.CheckRuns })
	if err != nil {
		return ciObservation{}, err
	}
	checkRuns = slices.DeleteFunc(checkRuns, func(r *github.CheckRun) bool { return hidden[r.GetCheckSuite().GetID()] })
	statuses, err := getPages(ctx, w.api, commitPath+"/status", nil,
		func(p github.CombinedStatus) []*github.RepoStatus { return p.Statuses })
	if err != nil {
		return ciObservation{}, err
	}
	contexts := restContexts(checkRuns, statuses, runs)
	if w.requiredOnly {
		if err := w.markRequired(ctx, contexts); err != nil {
			return ciObservation{}, err
		}
	}
	return ciObservation{
		conflict: pr.GetMergeableState() == "dirty",
		checks:   ciChecks(contexts, w.requiredOnly),
		running:  slices.ContainsFunc(runs, func(r *github.WorkflowRun) bool { return r.GetStatus() != "completed" && !isHidden(r) }),
	}, nil
}

// isHidden reports whether r is one of the workflows GitHub runs by itself,
// such as Copilot reviewing, and keeps out of a pull request's checks, though
// REST lists them. Of these, it shows only code scanning.
func isHidden(r *github.WorkflowRun) bool {
	return r.GetEvent() == "dynamic" && !strings.HasPrefix(r.GetPath(), "dynamic/github-code-scanning/")
}

// markRequired sets IsRequired, which only GraphQL knows. It asks GraphQL
// only about checks it has not seen before.
func (w *ciWait) markRequired(ctx context.Context, contexts []checkContext) error {
	if slices.ContainsFunc(contexts, func(c checkContext) bool { _, known := w.isRequired[c.key()]; return !known }) {
		answers, err := w.target.checkContexts(ctx)
		if err != nil {
			return err
		}
		for _, c := range answers {
			w.isRequired[c.key()] = c.IsRequired
		}
	}
	for i, c := range contexts {
		contexts[i].IsRequired = w.isRequired[c.key()]
	}
	return nil
}

// restContexts are a commit's checks from REST in the shape GraphQL gives
// them, and the check runs in GraphQL's order, oldest suite first, which
// decides between two that started in the same second. A check run's workflow
// is known only through the check suite it shares with a workflow run.
func restContexts(checkRuns []*github.CheckRun, statuses []*github.RepoStatus, runs []*github.WorkflowRun) []checkContext {
	bySuite := map[int64]*github.WorkflowRun{}
	for _, r := range runs {
		bySuite[r.GetCheckSuiteID()] = r
	}
	slices.SortFunc(checkRuns, func(a, b *github.CheckRun) int {
		return cmp.Or(cmp.Compare(a.GetCheckSuite().GetID(), b.GetCheckSuite().GetID()), cmp.Compare(a.GetID(), b.GetID()))
	})
	var contexts []checkContext
	for _, r := range checkRuns {
		c := checkContext{Name: r.GetName(), Status: strings.ToUpper(r.GetStatus()), Conclusion: strings.ToUpper(r.GetConclusion()),
			StartedAt: r.GetStartedAt().Time, CompletedAt: r.GetCompletedAt().Time, DetailsURL: r.GetDetailsURL()}
		run := bySuite[r.GetCheckSuite().GetID()]
		c.CheckSuite.WorkflowRun.Event = run.GetEvent()
		c.CheckSuite.WorkflowRun.Workflow.Name = run.GetName()
		contexts = append(contexts, c)
	}
	for _, s := range statuses {
		contexts = append(contexts, checkContext{Context: s.GetContext(), State: strings.ToUpper(s.GetState()), TargetURL: s.GetTargetURL(),
			Description: s.GetDescription(), CreatedAt: s.GetCreatedAt().Time})
	}
	return contexts
}

// progress tells a person at a terminal that the state changed.
func (w *ciWait) progress(state ciState) {
	now := fmt.Sprintf("%.7s %s", w.head, state)
	if !w.io.ErrTerminal || now == w.shown {
		return
	}
	w.shown = now
	if len(w.seen.checks) > 0 {
		now += fmt.Sprintf(" (%s)", w.seen.checks)
	}
	fmt.Fprintln(w.io.Err, now)
}

func (w *ciWait) result() waitCIResult {
	return waitCIResult{number: w.target.number, head: w.head, state: w.seen.state(), checks: w.seen.checks, noChecks: w.noChecks,
		elapsed: w.cfg.Clock.Now().Sub(w.started)}
}

// outcome is the error a finished wait ends with.
func (w *ciWait) outcome() error {
	if w.seen.state() != ciConflict {
		return ciOutcome(w.seen.checks)
	}
	return &output.Error{Code: output.Unmet, Kind: "conflict",
		Message: fmt.Sprintf("pull request #%d has conflicts with %s, and GitHub starts no CI until they are resolved", w.target.number, w.base),
		Hint:    fmt.Sprintf("merge %s into the branch, resolve the conflicts and push, then run the same command again", w.base)}
}

// pushedHead is a branch on GitHub and the commit that git last pushed there.
// repo is empty when there is none.
type pushedHead struct{ repo, branch, sha string }

// to reports whether h is the branch p was pushed to.
func (p pushedHead) to(h *github.PullRequestBranch) bool {
	return p.repo != "" && p.branch == h.GetRef() && strings.EqualFold(p.repo, h.GetRepo().GetFullName())
}

// currentPush is the current branch where git push sends it, as its
// remote-tracking ref has it.
func currentPush(ctx context.Context, base repo.Repo) pushedHead {
	branch, err := repo.CurrentBranch(ctx)
	if err != nil {
		return pushedHead{}
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return pushedHead{}
	}
	remote, name, err := repo.PushTarget(ctx, branch)
	if err != nil {
		return pushedHead{}
	}
	if remote == "" {
		remote = baseRemote(remotes, base)
	}
	sha, err := repo.Rev(ctx, "refs/remotes/"+remote+"/"+name)
	i := slices.IndexFunc(remotes, func(r repo.Remote) bool { return r.Name == remote })
	if err != nil || i < 0 {
		return pushedHead{}
	}
	return pushedHead{remotes[i].Owner + "/" + remotes[i].Repo, name, sha}
}
