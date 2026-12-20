package commands

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// checkGrace is how long a commit's checks may take to appear. After a
// push or a new pull request it took 2.5 to 6 seconds.
const checkGrace = 30 * time.Second

// headObservation is one look at a pull request and its head commit.
type headObservation struct {
	pr     *github.PullRequest
	checks checkList
	// runs are the commit's GitHub Actions runs in the base repository.
	runs []*github.WorkflowRun
	// running is set while a GitHub Actions run for the commit has not
	// finished. A job that needs another has no check run until then.
	running bool
}

func (o headObservation) ciState() ciState {
	state := stateOf(o.checks)
	switch {
	case o.pr.GetMergeableState() == "dirty":
		return ciConflict
	case o.running && state != ciFailed:
		return ciPending
	}
	return state
}

// headWatch is a wait for something of a pull request's head commit.
type headWatch struct {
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
	// head is the commit waited for, and giveUp when to stop waiting for its
	// first check.
	head   string
	giveUp time.Time
	seen   headObservation
	// isRequired is, by checkContext.key, what GitHub said of each check.
	isRequired map[string]bool
	shown      string
}

func (a *app) watchHead(arg string, grace time.Duration) headWatch {
	return headWatch{app: a, arg: arg, grace: grace, started: a.cfg.Clock.Now(), isRequired: map[string]bool{}}
}

// refresh brings head and seen up to date. While GitHub still shows the commit
// before the pushed one, seen is empty.
func (w *headWatch) refresh(ctx context.Context) error {
	if w.target.client == nil {
		if err := w.resolve(ctx); err != nil {
			return err
		}
	}
	var pr github.PullRequest
	if err := w.api.Get(ctx, fmt.Sprintf("repos/%s/pulls/%d", w.target.base, w.target.number), &pr); err != nil {
		return err
	}
	if !w.follow(pr.GetHead()) {
		return nil
	}
	seen, err := w.observe(ctx, &pr)
	if err != nil {
		return err
	}
	w.seen = seen
	return nil
}

func (w *headWatch) resolve(ctx context.Context) error {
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
func (w *headWatch) follow(head *github.PullRequestBranch) bool {
	now, sha := w.cfg.Clock.Now(), head.GetSHA()
	stale := w.pushed.to(head) && sha != w.pushed.sha && now.Before(w.started.Add(w.grace))
	if stale {
		sha = w.pushed.sha
	} else {
		w.pushed = pushedHead{}
	}
	if sha != w.head {
		w.head, w.giveUp, w.seen = sha, now.Add(w.grace), headObservation{}
	}
	return !stale
}

func (w *headWatch) observe(ctx context.Context, pr *github.PullRequest) (headObservation, error) {
	repoPath := "repos/" + w.target.base.String()
	commitPath := repoPath + "/commits/" + w.head
	// The runs come first: once they have all finished, every check run exists.
	runs, err := getPages(ctx, w.api, repoPath+"/actions/runs", url.Values{"head_sha": {w.head}},
		func(p github.WorkflowRuns) []*github.WorkflowRun { return p.WorkflowRuns })
	if err != nil {
		return headObservation{}, err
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
			return headObservation{}, err
		}
		r.Name = workflow.Name
	}
	checkRuns, err := getPages(ctx, w.api, commitPath+"/check-runs", nil,
		func(p github.ListCheckRunsResults) []*github.CheckRun { return p.CheckRuns })
	if err != nil {
		return headObservation{}, err
	}
	checkRuns = slices.DeleteFunc(checkRuns, func(r *github.CheckRun) bool { return hidden[r.GetCheckSuite().GetID()] })
	statuses, err := getPages(ctx, w.api, commitPath+"/status", nil,
		func(p github.CombinedStatus) []*github.RepoStatus { return p.Statuses })
	if err != nil {
		return headObservation{}, err
	}
	contexts := restContexts(checkRuns, statuses, runs)
	if w.requiredOnly {
		if err := w.markRequired(ctx, contexts); err != nil {
			return headObservation{}, err
		}
	}
	return headObservation{
		pr:      pr,
		checks:  ciChecks(contexts, w.requiredOnly),
		runs:    runs,
		running: slices.ContainsFunc(runs, func(r *github.WorkflowRun) bool { return r.GetStatus() != "completed" && !isHidden(r) }),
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
func (w *headWatch) markRequired(ctx context.Context, contexts []checkContext) error {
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

// settled reports whether what was seen is good enough to end on with success:
// checks have had time to appear, for which left is how much more they need,
// and the branch is still at head. If not, again is when to look again.
func (w *headWatch) settled(ctx context.Context, left time.Duration) (ok bool, again time.Duration, err error) {
	if left > 0 {
		return false, left, nil
	}
	moved, err := w.branchMoved(ctx)
	return err == nil && !moved, 0, err
}

// checksDue is how much longer another check may take to appear next to those
// seen. A push or a new pull request sets updated_at, and GitHub's clock tells
// its age, since the local one may be wrong.
func (w *headWatch) checksDue() time.Duration {
	age := w.api.Now().Sub(w.seen.pr.GetUpdatedAt().Time)
	return min(w.giveUp.Sub(w.cfg.Clock.Now()), w.grace-age)
}

// branchMoved reports whether the pull request's branch is past head. For about
// a second after a push, the branch has the new commit and the pull request
// does not. It is false when the branch cannot be read, as in a private fork,
// and for a closed pull request, which keeps its head wherever the branch goes.
func (w *headWatch) branchMoved(ctx context.Context) (bool, error) {
	if w.seen.pr.GetState() == "closed" {
		return false, nil
	}
	head := w.seen.pr.GetHead()
	branch := url.URL{Path: head.GetRef()}
	var ref github.Reference
	err := w.api.Get(ctx, fmt.Sprintf("repos/%s/git/ref/heads/%s", head.GetRepo().GetFullName(), branch.EscapedPath()), &ref)
	if err != nil {
		if transient(err) {
			return false, err
		}
		return false, nil
	}
	return ref.GetObject().GetSHA() != w.head, nil
}

// progress tells a person at a terminal that the state changed.
func (w *headWatch) progress(state string) {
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

func (w *headWatch) elapsed() time.Duration { return w.cfg.Clock.Now().Sub(w.started) }

// conflict is the error for a pull request that conflicts with its base.
func (w *headWatch) conflict(consequence string) error {
	base := w.seen.pr.GetBase().GetRef()
	return &output.Error{Code: output.Unmet, Kind: "conflict",
		Message: fmt.Sprintf("pull request #%d has conflicts with %s%s", w.target.number, base, consequence),
		Hint:    fmt.Sprintf("merge %s into the branch, resolve the conflicts and push, then run the same command again", base)}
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
