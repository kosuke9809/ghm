package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

type prMergeFlags struct {
	merge, squash, rebase, deleteBranch, auto bool
	subject                                   string
	// body is nil without --body. An empty one is a message without a body.
	body *string
}

// mergePR is a pull request as far as merging it goes.
type mergePR struct {
	ID, Title, URL, State, MergeStateStatus, ReviewDecision string
	Number                                                  int
	HeadRefName, HeadRefOid, BaseRefName                    string
	IsDraft, IsMergeQueueEnabled, IsCrossRepository         bool
}

type stackEntry struct {
	Position    int
	PullRequest mergePR
}

const (
	mergePRFields = `id number title url state isDraft mergeStateStatus reviewDecision headRefName headRefOid baseRefName ` +
		`isMergeQueueEnabled isCrossRepository`
	prMergeQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){` +
		`mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed autoMergeAllowed defaultBranchRef{name} ` +
		`pullRequest(number:$number){` + mergePRFields + ` isInMergeQueue mergeCommit{oid} ` +
		`stack{baseRefName entries(first:100){nodes{position pullRequest{` + mergePRFields + `}} ` + pageInfoFields + `}}}}}`
	enableAutoMergeMutation = `mutation($input:EnablePullRequestAutoMergeInput!){enablePullRequestAutoMerge(input:$input){pullRequest{isInMergeQueue}}}`
)

// merging is what merging target does. The pull requests prs, the lowest
// first, go into the branch into together. The last one is target. Only a pull
// request of a GitHub stack has others below it.
type merging struct {
	target  prTarget
	prs     []mergePR
	into    string
	stacked bool

	inQueue       bool
	mergeCommit   string
	defaultBranch string
	// methods are those the repository allows, and autoMerge whether it allows
	// auto-merge.
	methods   []string
	autoMerge bool
}

func (m merging) pr() mergePR { return m.prs[len(m.prs)-1] }

// queued reports whether into takes pull requests only through a merge queue.
func (m merging) queued() bool { return m.prs[0].IsMergeQueueEnabled }

func (m merging) has(number int) bool {
	return slices.ContainsFunc(m.prs, func(p mergePR) bool { return p.Number == number })
}

func (t prTarget) readMerging(ctx context.Context) (merging, error) {
	var data struct {
		Repository struct {
			MergeCommitAllowed, SquashMergeAllowed, RebaseMergeAllowed, AutoMergeAllowed bool
			DefaultBranchRef                                                             struct{ Name string }
			PullRequest                                                                  struct {
				mergePR
				IsInMergeQueue bool
				MergeCommit    struct{ Oid string }
				Stack          *struct {
					BaseRefName string
					Entries     connection[stackEntry]
				}
			}
		}
	}
	if err := ghclient.GraphQL(ctx, t.client, prMergeQuery, t.vars(), &data); err != nil {
		return merging{}, err
	}
	r := data.Repository
	pr := r.PullRequest
	m := merging{target: t, prs: []mergePR{pr.mergePR}, into: pr.BaseRefName, stacked: pr.Stack != nil,
		inQueue: pr.IsInMergeQueue, mergeCommit: pr.MergeCommit.Oid, defaultBranch: r.DefaultBranchRef.Name, autoMerge: r.AutoMergeAllowed}
	for _, method := range []struct {
		name    string
		allowed bool
	}{{"merge", r.MergeCommitAllowed}, {"squash", r.SquashMergeAllowed}, {"rebase", r.RebaseMergeAllowed}} {
		if method.allowed {
			m.methods = append(m.methods, method.name)
		}
	}
	if pr.Stack == nil || pr.State == "MERGED" {
		return m, nil
	}

	m.into = pr.Stack.BaseRefName
	if pr.Stack.Entries.PageInfo.HasNextPage {
		return merging{}, fmt.Errorf("the stack of pull request #%d is too large to tell what merging it would merge", pr.Number)
	}
	entries := pr.Stack.Entries.Nodes
	slices.SortFunc(entries, func(a, b stackEntry) int { return cmp.Compare(a.Position, b.Position) })
	m.prs = nil
	for _, e := range entries {
		if e.PullRequest.State != "MERGED" {
			m.prs = append(m.prs, e.PullRequest)
		}
		if e.PullRequest.Number == pr.Number {
			return m, nil
		}
	}
	return merging{}, fmt.Errorf("GitHub lists a stack for pull request #%d that does not hold it", pr.Number)
}

// obstacle is the error for the lowest pull request that cannot merge now, or
// nil when GitHub may be asked to merge them all. A merge queue judges the
// rules of its branch itself.
func (m merging) obstacle(ctx context.Context) error {
	for _, pr := range m.prs {
		var err error
		switch state := pr.MergeStateStatus; {
		case pr.State == "CLOSED":
			err = notMergeable(mergeClosed, pr.Number, pr.BaseRefName)
		case pr.IsDraft:
			err = notMergeable(mergeDraft, pr.Number, pr.BaseRefName)
		case state == "DIRTY":
			err = m.restack(notMergeable(mergeConflict, pr.Number, pr.BaseRefName))
		case m.queued():
		case state == "BEHIND":
			err = m.restack(notMergeable(mergeBehind, pr.Number, pr.BaseRefName))
		case state == "BLOCKED":
			err = m.blocked(ctx, pr)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// restack corrects e's hint for a stack, whose branches have to stay in line.
func (m merging) restack(e *output.Error) error {
	if m.stacked {
		e.Hint = "rebase the stack and push, then run the same command again"
	}
	return e
}

// blocked says which rule of the base branch pr does not meet: a required
// check, else a review, else one that GitHub does not name.
func (m merging) blocked(ctx context.Context, pr mergePR) error {
	contexts, err := m.checksOf(ctx, pr)
	if err != nil {
		return err
	}
	if e, ok := errors.AsType[*output.Error](ciOutcome(ciChecks(contexts, true))); ok {
		e.Message = fmt.Sprintf("pull request #%d cannot merge: of the required checks, %s", pr.Number, e.Message)
		if e.Code == output.CIFailed {
			e.Hint = fmt.Sprintf("see why with `ghm ci logs %d -R %s`", pr.Number, m.target.base)
		}
		return e
	}
	e := &output.Error{Code: output.Unmet, Kind: "blocked"}
	switch pr.ReviewDecision {
	case "REVIEW_REQUIRED":
		e.Message, e.Hint = "a review has to approve it", "ask for a review, then run the same command again"
	case "CHANGES_REQUESTED":
		e.Message, e.Hint = "a review requested changes", "make the changes and ask for another review, then run the same command again"
	default:
		e.Message = fmt.Sprintf("a rule of %s is not met, such as a required check that has not started or an unresolved conversation", pr.BaseRefName)
		e.Hint = fmt.Sprintf("see which one at %s", pr.URL)
	}
	e.Message = fmt.Sprintf("pull request #%d cannot merge: %s", pr.Number, e.Message)
	return e
}

// unknown reports whether GitHub is still working out if one of them can merge.
func (m merging) unknown() bool {
	return slices.ContainsFunc(m.prs, func(p mergePR) bool { return p.State == "OPEN" && p.MergeStateStatus == "UNKNOWN" })
}

func (m merging) checksOf(ctx context.Context, pr mergePR) ([]checkContext, error) {
	return prTarget{m.target.base, m.target.client, pr.Number}.checkContexts(ctx)
}

// The states of mergeResult.
const (
	resultMerged    = "merged"
	resultQueued    = "queued"
	resultAutoMerge = "auto_merge"
	resultPending   = "pending"
)

// mergeResult is what pr merge did.
type mergeResult struct {
	state, method, sha string
	already            bool
	base               string
	prs                mergeItems
	deleted            deletedBranches
	switchedTo         string
	warnings           []string
}

type mergeItem struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Branch  string `json:"branch"`
	HeadSHA string `json:"head_sha"`
}

// mergeItems are in the order in which they merge.
type mergeItems []mergeItem

func (l mergeItems) String() string {
	names := make([]string, len(l))
	for i, p := range l {
		names[i] = fmt.Sprintf("#%d", p.Number)
	}
	return strings.Join(names, " ")
}

func (l mergeItems) last() mergeItem { return l[len(l)-1] }

var prMergeFields = []output.Field[mergeResult]{
	{Name: "number", Get: func(r mergeResult) any { return r.prs.last().Number }},
	{Name: "url", Get: func(r mergeResult) any { return r.prs.last().URL }},
	{Name: "state", Table: true, Get: func(r mergeResult) any { return r.state }},
	{Name: "already_merged", Get: func(r mergeResult) any { return r.already }},
	{Name: "pull_requests", Table: true, Get: func(r mergeResult) any { return r.prs }},
	{Name: "base", Table: true, Get: func(r mergeResult) any { return r.base }},
	{Name: "method", Table: true, Get: func(r mergeResult) any { return r.method }},
	{Name: "sha", Table: true, Get: func(r mergeResult) any { return r.sha }},
	{Name: "deleted_branches", Table: true, Get: func(r mergeResult) any { return r.deleted }},
	{Name: "switched_to", Get: func(r mergeResult) any { return r.switchedTo }},
	{Name: "warnings", Get: func(r mergeResult) any { return r.warnings }},
}

func newPRMerge(a *app) *cobra.Command {
	var f prMergeFlags
	var body string
	cmd := &cobra.Command{
		Use:   "merge [<number> | <url> | <branch>]",
		Short: "Merge a pull request",
		Long: "Merge a pull request. Without an argument, merge the one whose head is the current branch; with -R, an argument is " +
			"required. Without --merge, --squash or --rebase, ask at the terminal which of the repository's methods to use, and " +
			"without a terminal exit 2.\n\n" +
			"A pull request in a GitHub stack merges together with every open one below it, all of them or none. The question, " +
			"--dry-run and the result name each pull request that merges. GitHub does this in the background, and ghm waits up to " +
			"90 seconds for it. After that it exits 124 with state pending, and the same command waits on. --subject and --body " +
			"are for the commit of the pull request you name; those below get GitHub's default. GitHub then rebases the branches " +
			"above onto the base branch, so fetch them before you go on.\n\n" +
			"Only the commits that ghm has seen merge. When someone pushes in between, nothing merges, and ghm exits 9.\n\n" +
			"Like gh, ghm merges although a check failed that the base branch does not require, and warns about it. Use `ghm wait " +
			"mergeable` first when every check matters.\n\n" +
			"--auto merges at once when GitHub would, and otherwise enables auto-merge, so that GitHub merges later (state " +
			"auto_merge). It does not work for a stack. When the base branch has a merge queue, the pull request goes there instead " +
			"(state queued, or auto_merge until its checks pass), and the queue picks the method.\n\n" +
			"--delete-branch deletes the branch on GitHub and here after the merge, for a stack those of all that merged. Here, that " +
			"moves you from the branch to the base branch first, and -R leaves your branches alone. A branch stays, with a warning, " +
			"when it is the default branch, another open pull request uses it, it has commits that did not merge, or it is in a fork.\n\n" +
			"Exits 0 when it merged, also when it had merged before (already_merged is true then). Otherwise nothing merged:\n" +
			"  8   ci_failed      a required check failed\n" +
			"  9   conflict, behind, draft, closed, blocked (a review or another rule), head_moved, merge_in_progress,\n" +
			"      not_mergeable or merge_failed (the message has GitHub's reason)\n" +
			"  10  pending        a required check has not finished",
		Example: "  ghm pr merge 123 --squash --delete-branch --yes\n" +
			"  ghm pr merge 123 --squash --dry-run --json\n" +
			"  ghm pr merge 123 --merge --subject \"Add the thing (#123)\" --body \"\" --yes\n" +
			"  ghm pr merge 123 --squash --auto --yes\n" +
			"  ghm pr merge 123 --rebase --yes --json state,sha,pull_requests",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryIrreversible, asksLaterKey: ""},
	}
	out := output.BindObject(cmd, prMergeFields)
	flags := cmd.Flags()
	flags.BoolVarP(&f.merge, "merge", "m", false, "Merge the commits with the base branch")
	flags.BoolVarP(&f.squash, "squash", "s", false, "Squash the commits into one commit and merge it into the base branch")
	flags.BoolVarP(&f.rebase, "rebase", "r", false, "Rebase the commits onto the base branch")
	flags.BoolVarP(&f.deleteBranch, "delete-branch", "d", false, "Delete the local and remote branch after merge")
	flags.BoolVar(&f.auto, "auto", false, "Automatically merge only after necessary requirements are met")
	flags.StringVarP(&f.subject, "subject", "t", "", "Subject `text` for the merge commit")
	flags.StringVarP(&body, "body", "b", "", "Body `text` for the merge commit")
	cmd.MarkFlagsMutuallyExclusive("merge", "squash", "rebase")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("body") {
			f.body = &body
		}
		arg := optionalArg(args)
		if arg == "" && a.repo != "" {
			return output.UsageError("a pull request is required with -R", "pass its number, URL or branch")
		}
		run := &prMerge{app: a, flags: f, json: out.JSON()}
		return run.runAndPrint(cmd.Context(), out, arg)
	}
	return cmd
}

// prMerge is one run of pr merge, or of stack merge when stack is set.
type prMerge struct {
	*app
	flags prMergeFlags
	json  bool
	// stack requires the pull request to be in a GitHub stack, and lets a
	// number name a stack.
	stack  bool
	m      merging
	result mergeResult
}

// runAndPrint runs p and prints its result. A timeout ends with an error
// next to the result, and leaves the merge running.
func (p *prMerge) runAndPrint(ctx context.Context, out *output.Object[mergeResult], arg string) error {
	err := p.run(ctx, arg)
	if p.dryRun || p.result.state == "" {
		return err
	}
	return errors.Join(out.Print(p.io, p.result), err)
}

// warn adds a warning to the result. A person gets it on stderr too, before any
// question. With --json, stderr is for a JSON error only.
func (p *prMerge) warn(format string, args ...any) {
	w := output.OneLine(fmt.Sprintf(format, args...))
	p.result.warnings = append(p.result.warnings, w)
	if !p.json || p.unconfirmed {
		fmt.Fprintln(p.io.Err, "warning:", w)
	}
}

// stateTries is how often to ask GitHub, a second apart, whether the pull
// request can merge. It works that out only when asked, after each push.
const stateTries = 5

func (p *prMerge) run(ctx context.Context, arg string) error {
	t, err := p.resolvePR(ctx, arg)
	if err != nil {
		return err
	}
	if p.stack {
		err = p.readStack(ctx, t, arg)
	} else {
		err = p.read(ctx, t)
	}
	if err != nil {
		return err
	}
	pr := p.m.pr()
	p.result = mergeResult{base: p.m.into, deleted: deletedBranches{}, warnings: []string{}}
	for _, pr := range p.m.prs {
		p.result.prs = append(p.result.prs, mergeItem{pr.Number, pr.Title, pr.URL, pr.HeadRefName, pr.HeadRefOid})
	}
	p.log.Repo, p.log.Target, p.log.Result.URL = t.base.String(), p.result.prs.String(), pr.URL

	if pr.State == "MERGED" {
		p.result.state, p.result.already, p.result.sha = resultMerged, true, p.m.mergeCommit
		branches, err := p.branchesToDelete(ctx)
		if err != nil || len(branches) == 0 {
			return err
		}
		what := append([]string{fmt.Sprintf("Pull request #%d is merged already.", pr.Number)}, branches.plan()...)
		if err := p.consent(plainLines(what) + cannotUndo); err != nil {
			return err
		}
		p.deleteBranches(ctx, branches)
		return nil
	}
	if p.m.inQueue {
		p.result.state = resultQueued
		p.warn("pull request #%d is in the merge queue already", pr.Number)
		return nil
	}
	if arg == "" {
		if local, err := repo.Rev(ctx, "HEAD"); err == nil && local != pr.HeadRefOid {
			p.warn("your branch is not at %.7s, the head of pull request #%d; commits that are not pushed do not merge", pr.HeadRefOid, pr.Number)
		}
	}
	return p.merge(ctx)
}

// read reads what merging t would do.
func (p *prMerge) read(ctx context.Context, t prTarget) error {
	for try := 1; ; try++ {
		var err error
		if p.m, err = t.readMerging(ctx); err != nil || !p.m.unknown() || try == stateTries {
			return err
		}
		if err := p.cfg.Clock.Sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

// merge merges a pull request that is not merged yet, or leaves it to GitHub to
// do so later.
func (p *prMerge) merge(ctx context.Context) error {
	pr := p.m.pr()
	later := !p.m.stacked && (p.m.queued() || p.flags.auto && !mergeableNow(pr.MergeStateStatus))
	if p.m.queued() && p.flags.deleteBranch {
		return output.UsageError(fmt.Sprintf("--delete-branch does not work with the merge queue of %s", p.m.into),
			"leave it out, and delete the branch once the queue has merged the pull request")
	}
	if later {
		if err := p.cannotMergeLater(); err != nil {
			return err
		}
	} else if err := p.m.obstacle(ctx); err != nil {
		return p.suggestAuto(err)
	}
	if err := p.chooseMethod(); err != nil {
		return err
	}
	if !later && !p.m.queued() {
		if err := p.warnOfChecks(ctx); err != nil {
			return err
		}
	}
	var branches deletedBranches
	if later && p.flags.deleteBranch {
		p.warn("the branch stays, since the pull request does not merge yet")
	} else {
		var err error
		if branches, err = p.branchesToDelete(ctx); err != nil {
			return err
		}
	}

	summary := mergeSummary{Action: resultMerged, Method: p.result.method, Base: p.m.into, PullRequests: p.result.prs,
		Warnings: p.result.warnings, branches: branches}
	switch {
	case p.m.queued():
		summary.Action = resultQueued
	case later:
		summary.Action = resultAutoMerge
	}
	p.planSummary = summary
	if err := p.consent(summary.String() + cannotUndo); err != nil {
		return err
	}

	var err error
	switch {
	case later:
		p.result.state, err = p.enableAutoMerge(ctx)
	case p.m.stacked:
		p.result.state, p.result.sha, err = p.mergeStack(ctx)
	default:
		p.result.state, p.result.sha, err = p.mergeOne(ctx)
	}
	if err != nil && p.result.state == "" {
		err = p.explain(ctx, err)
	}
	if err != nil || (p.result.state != resultMerged && !p.dryRun) {
		return err
	}
	p.deleteBranches(ctx, branches)
	return nil
}

// mergeableNow reports whether GitHub merges a pull request in this state at
// once, and refuses to enable auto-merge for it.
func mergeableNow(state string) bool {
	return state == "CLEAN" || state == "HAS_HOOKS" || state == "UNSTABLE"
}

func (p *prMerge) cannotMergeLater() error {
	pr := p.m.pr()
	switch {
	case pr.State == "CLOSED":
		return notMergeable(mergeClosed, pr.Number, pr.BaseRefName)
	case !p.m.autoMerge && !p.m.queued():
		return &output.Error{Code: output.Unmet, Kind: "auto_merge_disabled",
			Message: fmt.Sprintf("pull request #%d cannot merge yet, and %s does not allow auto-merge", pr.Number, p.m.target.base),
			Hint:    fmt.Sprintf("wait with `ghm wait mergeable %d -R %s --timeout 9m`, then merge without --auto", pr.Number, p.m.target.base)}
	}
	return nil
}

// suggestAuto adds to err, which keeps the pull request from merging now, how
// to wait until it can.
func (p *prMerge) suggestAuto(err error) error {
	e, ok := errors.AsType[*output.Error](err)
	if !ok {
		return err
	}
	switch {
	case p.flags.auto && p.m.stacked:
		e.Hint += fmt.Sprintf("; --auto does not work for a stack, so wait with `ghm wait mergeable %d -R %s --timeout 9m`", p.m.pr().Number, p.m.target.base)
	case p.m.autoMerge && !p.m.stacked && (e.Kind == "blocked" || e.Code == output.Pending):
		e.Hint += "; or pass --auto to let GitHub merge it once it can"
	}
	return e
}

// warnOfChecks warns of checks that did not pass, and that the base branch does
// not require.
func (p *prMerge) warnOfChecks(ctx context.Context) error {
	for _, pr := range p.m.prs {
		if pr.MergeStateStatus != "UNSTABLE" {
			continue
		}
		contexts, err := p.m.checksOf(ctx, pr)
		if err != nil {
			return err
		}
		p.warn("not all checks of pull request #%d passed, though none of those is required: %s", pr.Number, summary(ciChecks(contexts, false)))
	}
	return nil
}

// chooseMethod sets the result's method from the flags, or asks for it.
func (p *prMerge) chooseMethod() error {
	var method string
	switch {
	case p.flags.merge:
		method = "merge"
	case p.flags.squash:
		method = "squash"
	case p.flags.rebase:
		method = "rebase"
	}
	allowed := strings.Join(p.m.methods, ", ")
	switch {
	case p.m.queued():
		if method != "" || p.flags.subject != "" || p.flags.body != nil {
			p.warn("the merge queue of %s sets the method and the commit message, not your flags", p.m.into)
		}
		return nil
	case method == "" && !p.io.Interactive:
		return output.UsageError("--merge, --squash or --rebase is required when stdin is not a terminal",
			fmt.Sprintf("%s allows: %s", p.m.target.base, allowed))
	case method == "":
		var err error
		if method, err = p.askMethod(); err != nil {
			return err
		}
	case !slices.Contains(p.m.methods, method):
		return &output.Error{Code: output.Usage, Kind: "method_not_allowed",
			Message: fmt.Sprintf("%s does not allow --%s", p.m.target.base, method), Hint: "it allows: " + allowed,
			Extra: map[string]any{"allowed_methods": p.m.methods}}
	}
	p.result.method = method
	return nil
}

func (p *prMerge) askMethod() (string, error) {
	fmt.Fprintf(p.io.Err, "How should pull request #%d merge?\n", p.m.pr().Number)
	for i, method := range p.m.methods {
		fmt.Fprintf(p.io.Err, "  %d. %s\n", i+1, method)
	}
	fmt.Fprint(p.io.Err, "Number: ")
	answer := p.readLine()
	n, err := strconv.Atoi(answer)
	if err != nil || n < 1 || n > len(p.m.methods) {
		return "", output.UsageError(fmt.Sprintf("invalid choice %q", answer), fmt.Sprintf("enter a number from 1 to %d", len(p.m.methods)))
	}
	return p.m.methods[n-1], nil
}

// mergeSummary says what a merge would do, before it does.
type mergeSummary struct {
	// Action is the state that the merge ends in.
	Action       string     `json:"state"`
	Method       string     `json:"method"`
	Base         string     `json:"base"`
	PullRequests mergeItems `json:"pull_requests"`
	Warnings     []string   `json:"warnings"`
	branches     deletedBranches
}

func (s mergeSummary) String() string {
	var lines []string
	switch s.Action {
	case resultQueued:
		lines = append(lines, fmt.Sprintf("Add to the merge queue of %s:", s.Base))
	case resultAutoMerge:
		lines = append(lines, fmt.Sprintf("Merge into %s (%s), once its requirements are met:", s.Base, s.Method))
	default:
		lines = append(lines, fmt.Sprintf("Merge into %s (%s):", s.Base, s.Method))
	}
	for _, p := range s.PullRequests {
		lines = append(lines, fmt.Sprintf("  #%d %s (%s at %.7s)", p.Number, p.Title, p.Branch, p.HeadSHA))
	}
	return plainLines(append(lines, s.branches.plan()...))
}

const cannotUndo = "\nThis cannot be undone."

// plainLines joins lines for a person who decides on them. The titles and
// branch names in a line are someone else's, and cannot break out of it.
func plainLines(lines []string) string {
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = output.OneLine(line)
	}
	return strings.Join(plain, "\n")
}

// mergeOne merges a pull request that is not in a stack.
func (p *prMerge) mergeOne(ctx context.Context) (state, sha string, err error) {
	pr := p.m.pr()
	body := map[string]any{"merge_method": p.result.method, "sha": pr.HeadRefOid}
	if p.flags.subject != "" {
		body["commit_title"] = p.flags.subject
	}
	if p.flags.body != nil {
		body["commit_message"] = *p.flags.body
	}
	var merged github.PullRequestMergeResult
	if _, err := p.send(ctx, p.m.target.client, request{Method: http.MethodPut,
		Path: fmt.Sprintf("repos/%s/pulls/%d/merge", p.m.target.base, pr.Number), Body: body}, &merged); err != nil {
		return "", "", err
	}
	return resultMerged, merged.GetSHA(), nil
}

// mergeStack merges a pull request of a stack and those below it.
func (p *prMerge) mergeStack(ctx context.Context) (state, sha string, err error) {
	action, head := "merge_queue", p.m.pr().HeadRefOid
	body := github.PullRequestMergeAsyncRequest{MergeAction: &action, SHA: &head}
	if !p.m.queued() {
		action = "direct_merge"
		body.MergeMethod, body.CommitTitle, body.CommitMessage = &p.result.method, optional(p.flags.subject), p.flags.body
	}
	result, err := p.mergeAsync(ctx, p.m.target, body)
	switch result.GetStatus() {
	case asyncMerged:
		state = resultMerged
	case asyncEnqueued:
		state = resultQueued
	case asyncPending:
		state = resultPending
	}
	return state, result.GetDetails().GetSHA(), err
}

// enableAutoMerge leaves the merge to GitHub, as gh does also to add to a merge
// queue.
func (p *prMerge) enableAutoMerge(ctx context.Context) (state string, err error) {
	pr := p.m.pr()
	input := map[string]any{"pullRequestId": pr.ID, "expectedHeadOid": pr.HeadRefOid}
	if !p.m.queued() {
		input["mergeMethod"] = strings.ToUpper(p.result.method)
		if p.flags.subject != "" {
			input["commitHeadline"] = p.flags.subject
		}
		if p.flags.body != nil {
			input["commitBody"] = *p.flags.body
		}
	}
	var data struct {
		EnablePullRequestAutoMerge struct {
			PullRequest struct{ IsInMergeQueue bool }
		}
	}
	if err := p.mutate(ctx, p.m.target.client, enableAutoMergeMutation, map[string]any{"input": input}, &data); err != nil {
		return "", err
	}
	if data.EnablePullRequestAutoMerge.PullRequest.IsInMergeQueue {
		return resultQueued, nil
	}
	return resultAutoMerge, nil
}

// explain looks at the pull request again after GitHub did not merge it, or
// did not say. GitHub can have merged it although the answer got lost. If not,
// what is in the way now tells more than a refusal, which never says which
// pull request of a stack it is about.
func (p *prMerge) explain(ctx context.Context, err error) error {
	refusal := output.Classify(err)
	refused := isStatus(err, http.StatusMethodNotAllowed) || isStatus(err, http.StatusConflict) || refusal.Kind == "merge_failed"
	if !refused && !transient(err) {
		return err
	}
	now, readErr := p.m.target.readMerging(ctx)
	if readErr != nil {
		return err
	}
	if now.pr().State == "MERGED" && now.pr().HeadRefOid == p.m.pr().HeadRefOid {
		p.result.state, p.result.sha = resultMerged, now.mergeCommit
		return nil
	}
	if !refused {
		refusal.Hint = "run the same command again; it does not merge twice"
		return refusal
	}
	if isStatus(err, http.StatusConflict) || now.pr().HeadRefOid != p.m.pr().HeadRefOid {
		return &output.Error{Code: output.Unmet, Kind: "head_moved",
			Message: fmt.Sprintf("nothing was merged: someone pushed to pull request #%d after %.7s", p.m.pr().Number, p.m.pr().HeadRefOid),
			Hint:    "look at the new commits, then run the same command again"}
	}
	if obstacle := now.obstacle(ctx); obstacle != nil {
		return obstacle
	}
	if resp, ok := errors.AsType[*github.ErrorResponse](err); ok {
		return &output.Error{Code: output.Unmet, Kind: "not_mergeable", Message: "nothing was merged: " + resp.Message}
	}
	return refusal
}
