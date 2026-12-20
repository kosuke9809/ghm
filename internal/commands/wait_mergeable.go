package commands

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// mergeState is what wait mergeable makes of a pull request. All but
// mergePending end the wait.
type mergeState string

const (
	mergePending  mergeState = "pending"
	mergeReady    mergeState = "mergeable"
	mergeMerged   mergeState = "merged"
	mergeClosed   mergeState = "closed"
	mergeDraft    mergeState = "draft"
	mergeConflict mergeState = "conflict"
	mergeBehind   mergeState = "behind"
	mergeHasHooks mergeState = "has_hooks"
	mergeCIFailed mergeState = "ci_failed"
)

// mergeState judges o. What only someone's work on the pull request can change
// ends the wait. GitHub calls a draft or closed pull request clean too.
func (o headObservation) mergeState() mergeState {
	checks := o.ciState()
	switch state := o.pr.GetMergeableState(); {
	case o.pr.GetMerged():
		return mergeMerged
	case o.pr.GetState() == "closed":
		return mergeClosed
	case o.pr.GetDraft():
		return mergeDraft
	case checks == ciConflict:
		return mergeConflict
	case state == "behind":
		return mergeBehind
	case state == "has_hooks":
		return mergeHasHooks
	case checks == ciFailed:
		return mergeCIFailed
	case state == "clean" && checks != ciPending:
		return mergeReady
	}
	return mergePending
}

type waitMergeableResult struct {
	number    int
	state     mergeState
	mergeable string
	head      string
	checks    checkList
	elapsed   time.Duration
}

var waitMergeableFields = tableOf([]output.Field[waitMergeableResult]{
	{Name: "number", Get: func(r waitMergeableResult) any { return r.number }},
	{Name: "state", Get: func(r waitMergeableResult) any { return r.state }},
	{Name: "mergeable_state", Get: func(r waitMergeableResult) any { return r.mergeable }},
	{Name: "head_sha", Get: func(r waitMergeableResult) any { return r.head }},
	{Name: "checks", Get: func(r waitMergeableResult) any { return r.checks }},
	{Name: "elapsed_seconds", Get: func(r waitMergeableResult) any { return int(r.elapsed.Seconds()) }},
}, "state", "mergeable_state", "head_sha", "checks")

func newWaitMergeable(a *app) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "mergeable [<number> | <url> | <branch>] --timeout <duration>",
		Short: "Wait for a pull request to become mergeable",
		Long: "Wait until GitHub calls a pull request clean: no conflicts, every check passed, and every rule of the base " +
			"branch met. Without an argument, use the pull request whose head is the current branch. A push while " +
			"waiting moves the wait to the new head commit.\n\n" +
			"GitHub's mergeable_state decides, together with the checks. It keeps waiting while checks run (unstable), " +
			"a review or a required check is missing (blocked), or GitHub is still working it out (unknown).\n\n" +
			"Exits 0 when the state is clean; 9 when waiting cannot help, with the reason in state and in the error's " +
			"kind; and 124 at --timeout, with the state so far on stdout. After 124, run the same command again. The " +
			"reasons for 9 are:\n" +
			"  ci_failed  a check failed or was cancelled, required or not\n" +
			"  conflict   it conflicts with its base branch (dirty)\n" +
			"  behind     its base branch requires it to be up to date, and it is not\n" +
			"  draft      it is a draft, even when GitHub calls it clean\n" +
			"  closed     it was closed without merging\n" +
			"  merged     it was merged already\n" +
			"  has_hooks  pre-receive hooks decide, so it never becomes clean\n\n" +
			"After a push, a pull request looks clean until its checks appear. So clean counts only 30 seconds after the " +
			"pull request last changed, or after the wait first saw its head commit, whichever is earlier.",
		Example: "  ghm wait mergeable --timeout 9m\n" +
			"  ghm wait mergeable 123 --timeout 9m --json state,mergeable_state,checks\n" +
			"  ghm wait mergeable my-branch --timeout 90s --json --jq .state",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, waitMergeableFields)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Give up after this `duration`, such as 90s or 9m (required)")
	_ = cmd.MarkFlagRequired("timeout")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runWait(cmd.Context(), a, out, timeout, &mergeWait{headWatch: a.watchHead(optionalArg(args), checkGrace), state: mergePending})
	}
	return cmd
}

// mergeWait is one run of wait mergeable.
type mergeWait struct {
	headWatch
	state mergeState
}

func (w *mergeWait) look(ctx context.Context) (done bool, again time.Duration, err error) {
	if err := w.refresh(ctx); err != nil {
		return false, 0, err
	}
	w.progress(w.mergeableState())
	w.state = w.seen.mergeState()
	if w.state != mergeReady {
		return w.state != mergePending, 0, nil
	}
	w.state = mergePending
	if left := w.checksDue(); left > 0 {
		return false, left, nil
	}
	moved, err := w.branchMoved(ctx)
	if err != nil || moved {
		return false, 0, err
	}
	w.state = mergeReady
	return true, 0, nil
}

// checksDue is how much longer clean may only mean that no check has appeared
// yet. A push or a new pull request sets updated_at, and GitHub's clock tells
// its age, since the local one may be wrong.
func (w *mergeWait) checksDue() time.Duration {
	age := w.api.Now().Sub(w.seen.pr.GetUpdatedAt().Time)
	return min(w.giveUp.Sub(w.cfg.Clock.Now()), w.grace-age)
}

// branchMoved reports whether the pull request's branch is past head. For about
// a second after a push, the branch has the new commit and the pull request
// does not. It is false when the branch cannot be read, as in a private fork.
func (w *mergeWait) branchMoved(ctx context.Context) (bool, error) {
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

// mergeableState is GitHub's own word, which is unknown while it has none.
func (w *mergeWait) mergeableState() string { return cmp.Or(w.seen.pr.GetMergeableState(), "unknown") }

func (w *mergeWait) result() waitMergeableResult {
	return waitMergeableResult{number: w.target.number, state: w.state, mergeable: w.mergeableState(), head: w.head, checks: w.seen.checks, elapsed: w.elapsed()}
}

// outcome is the error a finished wait ends with.
func (w *mergeWait) outcome() error {
	base := w.seen.pr.GetBase().GetRef()
	unmet := &output.Error{Code: output.Unmet, Kind: string(w.state)}
	switch w.state {
	case mergeConflict:
		return w.conflict("")
	case mergeCIFailed:
		unmet.Message = ciOutcome(w.seen.checks).Error()
		unmet.Hint = "fix the failed checks and push, or rerun them, then run the same command again"
	case mergeBehind:
		unmet.Message = fmt.Sprintf("pull request #%d is behind %s, which requires it to be up to date", w.target.number, base)
		unmet.Hint = fmt.Sprintf("merge %s into the branch and push, then run the same command again", base)
	case mergeDraft:
		unmet.Message = fmt.Sprintf("pull request #%d is a draft", w.target.number)
		unmet.Hint = "mark it ready for review, then run the same command again"
	case mergeClosed:
		unmet.Message = fmt.Sprintf("pull request #%d is closed", w.target.number)
		unmet.Hint = "reopen it, then run the same command again"
	case mergeMerged:
		unmet.Message = fmt.Sprintf("pull request #%d is already merged", w.target.number)
	case mergeHasHooks:
		unmet.Message = fmt.Sprintf("pull request #%d has pre-receive hooks, so GitHub never calls it clean", w.target.number)
		unmet.Hint = "try to merge it; the hooks decide then"
	default:
		return nil
	}
	return unmet
}
