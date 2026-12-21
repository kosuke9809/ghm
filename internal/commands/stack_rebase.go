package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
	"github.com/kosuke9809/ghm/internal/stack"
)

type rebaseFlags struct {
	upstack, downstack, noTrunk, acceptBaseChange, cont, abort bool
	remote                                                     string
}

func newStackRebase(a *app) *cobra.Command {
	var f rebaseFlags
	cmd := &cobra.Command{
		Use:   "rebase [<branch>]",
		Short: "Rebase the stack's branches onto each other, without pushing",
		Long: "Fetch the trunk and the branches of the stack, and rebase each branch onto the one below it, the lowest onto " +
			"the trunk, in one git rebase that moves every branch or none. Only the commits after where a branch was built " +
			"move, so those of a branch below that was amended or squash-merged do not come along. Merged branches are " +
			"skipped, and a branch that the remote has moved on takes the remote's commits first. <branch> picks the stack, " +
			"and the place for --upstack and --downstack (default: the current branch).\n\n" +
			"On a conflict git stops in the rebase as usual: resolve the files, `git add` them, and run --continue. --abort " +
			"puts every branch back.\n\n" +
			"When GitHub moved the stack onto another base, rebase onto that. When the old base has commits that the new one " +
			"lacks, they are dropped only after you confirm, or with --accept-base-change.\n\n" +
			"Exits 7 on a conflict; 9 with uncommitted changes, a branch in another worktree, another rebase in progress, " +
			"or an unconfirmed base change.",
		Example:     "  ghm stack rebase\n  ghm stack rebase --upstack\n  ghm stack rebase --continue\n  ghm stack rebase --abort",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
	}
	out := output.BindObject(cmd, restackFields)
	flags := cmd.Flags()
	flags.BoolVar(&f.upstack, "upstack", false, "Only rebase the branches from the current one to the top")
	flags.BoolVar(&f.downstack, "downstack", false, "Only rebase the branches from the trunk to the current one")
	flags.BoolVar(&f.noTrunk, "no-trunk", false, "Leave the lowest branch where it is, and fetch nothing")
	flags.BoolVar(&f.acceptBaseChange, "accept-base-change", false, "Rebase onto the base that GitHub moved the stack to, without asking")
	flags.BoolVar(&f.cont, "continue", false, "Go on with the rebase once the conflicts are resolved")
	flags.BoolVar(&f.abort, "abort", false, "Stop the rebase, and put every branch back")
	flags.StringVar(&f.remote, "remote", "", "`name` of the remote to fetch from (default: that of the base repository)")
	cmd.MarkFlagsMutuallyExclusive("continue", "abort")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		var done restacked
		var err error
		switch {
		case f.cont:
			done, err = a.continueRestack(ctx)
		case f.abort:
			done, err = a.abortRestack(ctx)
		default:
			done, err = a.rebaseStack(ctx, optionalArg(args), f)
		}
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return nil
		case out.JSON():
			return out.Print(a.io, done)
		}
		fmt.Fprint(a.io.Out, done)
		return nil
	}
	return cmd
}

// restacked is what stack rebase or stack sync did.
type restacked struct {
	stack   stack.Stack
	rebased []string
	pulled  []string
	pushed  []string
	pruned  []string
	branch  string
	// aborted reports whether a rebase was given up.
	aborted bool
	// unstacked is the number of the stack on GitHub that sync unstacked.
	unstacked int
}

var restackFields = []output.Field[restacked]{
	{Name: "rebased", Get: func(d restacked) any { return append([]string{}, d.rebased...) }},
	{Name: "pulled", Get: func(d restacked) any { return append([]string{}, d.pulled...) }},
	{Name: "branch", Get: func(d restacked) any { return d.branch }},
}

func (d restacked) String() string {
	var b strings.Builder
	if d.unstacked > 0 {
		fmt.Fprintf(&b, "unstacked #%d on GitHub; the local stack %s is as it was, and nothing was pushed\n", d.unstacked, &d.stack)
		return b.String()
	}
	if d.aborted {
		b.WriteString("gave up the rebase; every branch of the stack is back where it was\n")
	}
	if len(d.pulled) > 0 {
		fmt.Fprintf(&b, "took the remote's %s\n", strings.Join(d.pulled, ", "))
	}
	switch {
	case len(d.rebased) > 0:
		fmt.Fprintf(&b, "rebased %s\n", strings.Join(d.rebased, ", "))
	case !d.aborted:
		fmt.Fprintf(&b, "every branch of %s is on the one below it\n", &d.stack)
	}
	if len(d.pushed) > 0 {
		fmt.Fprintf(&b, "pushed %s\n", strings.Join(d.pushed, ", "))
	}
	if len(d.pruned) > 0 {
		fmt.Fprintf(&b, "deleted the merged %s %s\n", plural(len(d.pruned), "branch", "branches"), strings.Join(d.pruned, ", "))
	}
	if d.branch != "" {
		fmt.Fprintf(&b, "on %s\n", d.branch)
	}
	return b.String()
}

func (a *app) rebaseStack(ctx context.Context, branch string, f rebaseFlags) (restacked, error) {
	r, err := a.startRestack(ctx, branch, f.remote)
	if err != nil {
		return restacked{}, err
	}
	if err := r.readGitHub(ctx, false); err != nil {
		return restacked{}, err
	}
	if f.noTrunk {
		err = r.setTrunk(ctx, false)
	} else {
		r.moveBase(ctx)
		if err = r.fetch(ctx); err == nil {
			err = r.settle(ctx, f.acceptBaseChange, false)
		}
	}
	if err != nil {
		return restacked{}, err
	}
	lo, hi := r.rangeFor(cmpOr(branch, r.current), f)
	return r.restack(ctx, lo, hi)
}

// tips is where a stack's branches and its trunk stand for a rebase.
type tips struct {
	// trunk is the commit that the lowest branch goes onto, and trunkName what
	// a person calls it: the trunk, or its remote-tracking branch.
	trunk, trunkName string
	// trunkBefore are commits that the trunk was at, which the lowest branch
	// may still be built on.
	trunkBefore []string
	// now are the commits that the branches are to have, before the rebase.
	// That is the remote's, for a branch that takes it.
	now map[string]string
	// before are the commits of the local branches when the command started.
	before map[string]string
	// prs are the pull requests of the branches.
	prs map[string]stackPR
}

// below is the commit that branch i of s goes on, and its name.
func (t tips) below(s *stack.Stack, i int) (string, string) {
	if name := s.Below(i); name != s.Trunk {
		return t.now[name], name
	}
	return t.trunk, t.trunkName
}

// move is one branch in a restack: its own commits, those after from, go on
// top of the move before it.
type move struct {
	branch  string
	from    string
	commits []string
}

// restack is the one git rebase that puts branches of a stack back on top of
// each other. The first move goes onto onto, each later one onto the move
// before it, and the rebase runs on the branch of the last one.
type restack struct {
	onto, ontoName string
	moves          []move
}

// planRestack plans the rebase of the unmerged branches of s from lo to hi.
// It starts at the lowest one that is not on what is below it, or that takes
// the remote's commits, and moves every one above that too.
func planRestack(ctx context.Context, s *stack.Stack, lo, hi int, t tips) (restack, error) {
	var r restack
	for i := lo; i <= hi; i++ {
		b := s.Branches[i]
		if b.Merged {
			continue
		}
		tip, ok := t.now[b.Name]
		if !ok {
			return restack{}, &output.Error{Code: output.Unmet, Kind: "missing_branch",
				Message: fmt.Sprintf("branch %q of the stack %s is not here", b.Name, s),
				Hint:    "check the stack out again with `ghm stack checkout <branch>`"}
		}
		onto, ontoName := t.below(s, i)
		if len(r.moves) == 0 {
			if tip == t.before[b.Name] && repo.IsAncestor(ctx, onto, tip) {
				continue
			}
			r.onto, r.ontoName = onto, ontoName
		}
		from, err := boundary(ctx, s, i, t)
		if err != nil {
			return restack{}, err
		}
		commits, err := repo.OwnCommits(ctx, t.trunk, from, tip)
		if err != nil {
			return restack{}, err
		}
		r.moves = append(r.moves, move{branch: b.Name, from: from, commits: commits})
	}
	return r, nil
}

// boundary is the commit after which branch i of s has its own commits: the
// latest of these that it has. What is below it now, the head of the merged
// pull request below it, the branch below it before, the base that ghm
// recorded, and where git's reflog says it forked from the branch below. A
// merge-base is not one of them: under an amended commit it would take the
// old one along.
func boundary(ctx context.Context, s *stack.Stack, i int, t tips) (string, error) {
	b := s.Branches[i]
	tip := t.now[b.Name]
	onto, ontoName := t.below(s, i)
	candidates := []string{onto}
	if i == 0 {
		candidates = append(candidates, t.trunkBefore...)
	} else {
		lower := s.Branches[i-1]
		if lower.Merged {
			candidates = append(candidates, t.prs[lower.Name].HeadRefOid)
		}
		candidates = append(candidates, t.now[lower.Name], t.before[lower.Name])
	}
	candidates = append(candidates, b.Base, repo.ForkPoint(ctx, "refs/heads/"+s.Below(i), tip))
	best := ""
	for _, c := range candidates {
		if c != "" && c != best && repo.IsAncestor(ctx, c, tip) && (best == "" || repo.IsAncestor(ctx, best, c)) {
			best = c
		}
	}
	if best != "" {
		return best, nil
	}
	return "", &output.Error{Code: output.Unmet, Kind: "no_base",
		Message: fmt.Sprintf("cannot tell where the commits of %s start: it has none of the commits it was built on", b.Name),
		Hint:    fmt.Sprintf("rebase it yourself with `git rebase --onto %s <the commit before its first> %s`, and run this again", ontoName, b.Name)}
}

// todo is r as git rebase's todo list. The branch of the last move is the one
// that the rebase runs on, and the others get the commits they end at.
func (r restack) todo() []string {
	var lines []string
	for i, m := range r.moves {
		for _, c := range m.commits {
			lines = append(lines, "pick "+c)
		}
		if i < len(r.moves)-1 {
			lines = append(lines, "update-ref refs/heads/"+m.branch)
		}
	}
	return lines
}

// stackRebasePlan is the rebase that --dry-run holds back.
type stackRebasePlan struct {
	Onto string   `json:"onto"`
	Todo []string `json:"todo"`
}

func (p stackRebasePlan) print(w io.Writer) error {
	_, err := fmt.Fprintf(w, "git rebase --interactive --onto %s, with this todo list:\n  %s\n", p.Onto, strings.Join(p.Todo, "\n  "))
	return err
}

// rebaseNote is what a stack rebase keeps in git's directory while it is
// stopped, for the command that finishes it or gives it up.
type rebaseNote struct {
	// Branch is the branch to go back to.
	Branch string `json:"branch"`
	// Trunk is the trunk of the stack after the rebase, when GitHub moved it,
	// and TrunkAt the commit of the trunk that the rebase uses.
	Trunk   string `json:"trunk,omitempty"`
	TrunkAt string `json:"trunkAt"`
	// Moves are the branches that the rebase moves, with the commits they
	// were to have before it.
	Moves  [][2]string `json:"moves"`
	Merged []string    `json:"merged,omitempty"`
}

// runRestack runs r. When it stops, it marks the rebase with note and says
// why it stopped.
func (a *app) runRestack(ctx context.Context, r restack, note rebaseNote) error {
	top := r.moves[len(r.moves)-1].branch
	if a.dryRun {
		todo := r.todo()
		for i, line := range todo {
			if commit, ok := strings.CutPrefix(line, "pick "); ok {
				todo[i] = fmt.Sprintf("pick %.7s", commit)
			}
		}
		a.plan = append(a.plan, stackRebasePlan{Onto: fmt.Sprintf("%s (%.7s)", r.ontoName, r.onto), Todo: todo})
		return nil
	}
	file, err := os.CreateTemp("", "ghm-todo-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(strings.Join(r.todo(), "\n") + "\n")
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// git hands its todo list to the sequence editor, which puts this one in
	// its place. -c undoes what git config can say about that.
	env := []string{"GIT_SEQUENCE_EDITOR=cp " + shellQuote(file.Name())}
	message, err := repo.RunEnv(ctx, env, "-c", "rebase.missingCommitsCheck=ignore", "-c", "rebase.updateRefs=false",
		"rebase", "--interactive", "--empty=drop", "--no-autostash", "--onto", r.onto, r.moves[0].from, top)
	if err == nil {
		return nil
	}
	if op, opErr := repo.InProgress(ctx); opErr != nil || op.Name != "rebase" {
		return errors.Join(&output.Error{Code: output.Unmet, Kind: "rebase_refused", Message: message,
			Hint: "nothing was changed; commit or stash what is in the way, and run the same command again"}, opErr)
	}
	data, err := json.Marshal(note)
	if err == nil {
		err = repo.MarkStackRebase(ctx, data)
	}
	if err != nil {
		return err
	}
	return stopped(ctx, message)
}

// stopped says why the stack rebase in progress stopped.
func stopped(ctx context.Context, message string) error {
	root, err := repo.Root(ctx)
	if err != nil {
		return err
	}
	branch, err := repo.RebaseBuilding(ctx)
	if err != nil {
		return err
	}
	unmerged, marked, err := repo.ConflictedFiles(ctx, root)
	if err != nil {
		return err
	}
	const undo = "put every branch back with `ghm stack rebase --abort`"
	files := append(slices.Clone(unmerged), marked...)
	extra := map[string]any{"files": files, "branch": branch, "operation": "rebase"}
	switch {
	case len(files) == 0:
		// A hook refused a commit, or a file that git does not track is in
		// the way. What git says can quote commit messages.
		return &output.Error{Code: output.Unmet, Kind: "rebase_stopped", Message: output.OneLine(message),
			Hint: "check what git says, and run `ghm stack rebase --continue`; or " + undo, Extra: extra}
	case len(unmerged) == 0:
		return &output.Error{Code: output.Conflict, Kind: "conflict",
			Message: fmt.Sprintf("rebasing %s stopped, and there are still conflict markers in %s", branch, pathList(marked)),
			Hint: "resolve them, `git add` the files, and run `ghm stack rebase --continue`; if the lines belong there, " +
				"run `git rebase --continue` yourself first", Extra: extra}
	}
	return &output.Error{Code: output.Conflict, Kind: "conflict",
		Message: fmt.Sprintf("rebasing %s stopped; resolve the conflicts in %s", branch, pathList(unmerged)),
		Hint:    "edit the files, `git add` them, and run `ghm stack rebase --continue`; or " + undo, Extra: extra}
}

// stackRebaseInProgress returns the operation in progress, and the note of
// the stack rebase when it is one. It fails when another operation is in
// progress, and with want when none is.
func stackRebaseInProgress(ctx context.Context, want bool) (repo.Operation, *rebaseNote, error) {
	op, err := repo.InProgress(ctx)
	if err != nil {
		return op, nil, err
	}
	raw, err := repo.StackRebase(ctx)
	switch {
	case err != nil:
		return op, nil, err
	case op.Name != "" && raw == nil:
		return op, nil, inProgress("a "+op.Name+" that ghm stack rebase did not start is in progress here", op)
	case op.Name != "" && !want:
		return op, nil, &output.Error{Code: output.Unmet, Kind: "operation_in_progress", Message: "a rebase of the stack is in progress here",
			Hint: "finish it with `ghm stack rebase --continue`, or undo it with `ghm stack rebase --abort`", Extra: map[string]any{"operation": op.Name}}
	case op.Name == "" && want:
		return op, nil, &output.Error{Code: output.Unmet, Kind: "no_rebase", Message: "no rebase of a stack is in progress here",
			Hint: "start one with `ghm stack rebase`"}
	case raw == nil:
		return op, nil, nil
	}
	var note rebaseNote
	if err := json.Unmarshal(raw, &note); err != nil {
		return op, nil, fmt.Errorf("reading what ghm noted for the rebase: %w", err)
	}
	return op, &note, nil
}

func (a *app) continueRestack(ctx context.Context) (restacked, error) {
	op, note, err := stackRebaseInProgress(ctx, true)
	if err != nil {
		return restacked{}, err
	}
	root, err := repo.Root(ctx)
	if err != nil {
		return restacked{}, err
	}
	if unmerged, marked, err := repo.ConflictedFiles(ctx, root); err != nil {
		return restacked{}, err
	} else if len(unmerged)+len(marked) > 0 {
		return restacked{}, stopped(ctx, "")
	}
	if a.dryRun {
		_, err := a.git(ctx, "rebase", "--continue")
		return restacked{}, err
	}
	if message, err := repo.Run(ctx, "rebase", "--continue"); err != nil {
		if now, _ := repo.InProgress(ctx); now.Name == "rebase" {
			return restacked{}, stopped(ctx, message)
		}
		return restacked{}, err
	}
	return a.finishRestack(ctx, op.Branch, *note)
}

func (a *app) abortRestack(ctx context.Context) (restacked, error) {
	op, note, err := stackRebaseInProgress(ctx, true)
	if err != nil {
		return restacked{}, err
	}
	if _, err := a.git(ctx, "rebase", "--abort"); err != nil || a.dryRun {
		return restacked{}, err
	}
	done := restacked{aborted: true, branch: op.Branch}
	if note.Branch != "" && note.Branch != op.Branch {
		if err := a.switchTo(ctx, note.Branch, "", "--no-guess", note.Branch); err != nil {
			return done, err
		}
		done.branch = note.Branch
	}
	if store, err := openStacks(ctx); err == nil {
		if f, err := store.Read(); err == nil && f.Holding(op.Branch) != nil {
			done.stack = *f.Holding(op.Branch)
		}
	}
	return done, nil
}

// finishRestack comes after the rebase of the stack that has branch: it goes
// back to the branch where the rebase started, and records the stack as it is
// now, with where each branch is built.
func (a *app) finishRestack(ctx context.Context, branch string, note rebaseNote) (restacked, error) {
	done := restacked{branch: branch}
	for _, m := range note.Moves {
		if tip, _ := repo.Rev(ctx, "refs/heads/"+m[0]); tip != m[1] {
			done.rebased = append(done.rebased, m[0])
		}
	}
	if current, _ := repo.CurrentBranch(ctx); note.Branch != "" && note.Branch != current {
		if err := a.switchTo(ctx, note.Branch, "", "--no-guess", note.Branch); err != nil {
			return done, err
		}
	}
	done.branch = cmpOr(note.Branch, branch)
	store, err := openStacks(ctx)
	if err != nil {
		return done, err
	}
	err = a.changeStacks(ctx, store, func(f *stack.File) error {
		s := f.Holding(branch)
		if s == nil {
			return fmt.Errorf("branch %q is in no stack any more", branch)
		}
		if note.Trunk != "" {
			s.Trunk = note.Trunk
		}
		for i := range s.Branches {
			if slices.Contains(note.Merged, s.Branches[i].Name) {
				s.Branches[i].Merged = true
			}
		}
		recordBuiltOn(ctx, s, note.TrunkAt)
		done.stack = *s
		return nil
	})
	return done, err
}

// recordBuiltOn records as the base of each unmerged branch of s what is below
// it, when the branch has that: the branch below, or the trunk, or trunkAt,
// the commit of the trunk that the rebase used.
func recordBuiltOn(ctx context.Context, s *stack.Stack, trunkAt string) {
	for _, i := range s.Active() {
		b := &s.Branches[i]
		tip, err := repo.Rev(ctx, "refs/heads/"+b.Name)
		if err != nil {
			continue
		}
		below, _ := repo.Rev(ctx, "refs/heads/"+s.Below(i))
		candidates := []string{below}
		if s.Below(i) == s.Trunk {
			candidates = append(candidates, trunkAt)
		}
		for _, c := range candidates {
			if c != "" && repo.IsAncestor(ctx, c, tip) {
				b.Base = c
				break
			}
		}
	}
}

// restackRun is one stack rebase or sync, up to the rebase.
type restackRun struct {
	*app
	store stack.Store
	// stack is the stack as the run changes it, before it is kept.
	stack  *stack.Stack
	remote string
	// current is the branch that the run started on.
	current string
	tips    tips
	// trunk is the new trunk of the stack, when GitHub moved it, and oldTrunk
	// the commits that the old one is at.
	trunk    string
	oldTrunk []string
	// merged are the branches that GitHub says are merged and the stack does
	// not.
	merged []string
	// pulled are the branches that take the remote's commits.
	pulled []string
	// remoteHeads are the commits of the branches that the remote has, and
	// unfetched those branches whose commit --dry-run does not have here.
	remoteHeads map[string]string
	unfetched   []string
	// github is the stack on GitHub, or nil.
	github *github.PullRequestStackMinimal
	// forward moves the local trunk on to the remote's, or makes it, once
	// nothing refuses the run.
	forward func(context.Context) error
}

// startRestack reads the stack of branch, or of the current branch.
func (a *app) startRestack(ctx context.Context, branch, remote string) (*restackRun, error) {
	if _, _, err := stackRebaseInProgress(ctx, false); err != nil {
		return nil, err
	}
	store, err := openStacks(ctx)
	if err != nil {
		return nil, err
	}
	f, err := store.Read()
	if err != nil {
		return nil, err
	}
	current, err := currentStackBranch(ctx)
	if err != nil {
		return nil, err
	}
	s, err := stackOf(f, cmpOr(branch, current))
	if err != nil {
		return nil, err
	}
	r := &restackRun{app: a, store: store, stack: s, remote: cmpOr(remote, a.baseRemote(ctx)), current: current,
		tips: tips{now: map[string]string{}, before: map[string]string{}}}
	return r, r.readTips(ctx)
}

// readTips reads the commits of the stack's branches.
func (r *restackRun) readTips(ctx context.Context) error {
	found, err := repo.Tips(ctx, r.stack.Names())
	for name, tip := range found {
		if r.stack.Index(name) >= 0 {
			r.tips.now[name], r.tips.before[name] = tip.OID, tip.OID
		}
	}
	return err
}

func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// readGitHub reads the pull requests of the branches, and for a stack on
// GitHub, that stack. Without required, a failure only warns.
func (r *restackRun) readGitHub(ctx context.Context, required bool) error {
	_, prs, err := r.stackPRs(ctx, r.stack)
	if err == nil && r.stack.Number > 0 {
		var base repo.Repo
		var c *github.Client
		if base, c, err = r.baseClient(ctx, repo.Repo{}); err == nil {
			api := ghclient.NewConditional(c, requestTimeout)
			api.APIVersion = asyncMergeVersion
			r.github, err = getStack(ctx, api, base, r.stack.Number)
		}
	}
	if errors.Is(err, repo.ErrNoGitHubRemote) {
		err = nil
	}
	if err != nil {
		if required {
			return err
		}
		fmt.Fprintf(r.io.Err, "warning: could not read the stack on GitHub, so only the branches that the local stack has as merged are skipped: %v\n", err)
	}
	r.tips.prs = prs
	for i := range r.stack.Branches {
		b := &r.stack.Branches[i]
		if pr, ok := prs[b.Name]; ok && pr.State == "MERGED" && !b.Merged {
			b.Merged = true
			r.merged = append(r.merged, b.Name)
		}
	}
	return nil
}

// settle finds, once fetched, what to rebase onto, and which branches take
// the remote's commits.
func (r *restackRun) settle(ctx context.Context, acceptBaseChange, strict bool) error {
	if err := r.setTrunk(ctx, true); err != nil {
		return err
	}
	if err := r.confirmBaseChange(ctx, acceptBaseChange); err != nil {
		return err
	}
	return r.takeRemote(ctx, strict)
}

// moveBase takes in that GitHub moved the stack onto another base.
func (r *restackRun) moveBase(ctx context.Context) {
	next := r.github.GetBase().GetRef()
	if next == "" || next == r.stack.Trunk || !repo.ValidBranch(ctx, next) {
		return
	}
	for _, ref := range []string{"refs/heads/" + r.stack.Trunk, "refs/remotes/" + r.remote + "/" + r.stack.Trunk} {
		if tip, err := repo.Rev(ctx, ref); err == nil {
			r.oldTrunk = append(r.oldTrunk, tip)
		}
	}
	r.tips.trunkBefore = append(r.tips.trunkBefore, r.oldTrunk...)
	r.trunk, r.stack.Trunk = next, next
}

// confirmBaseChange asks before a rebase onto a new base drops commits of the
// old base that the new one lacks.
func (r *restackRun) confirmBaseChange(ctx context.Context, accept bool) error {
	lost := slices.ContainsFunc(r.oldTrunk, func(tip string) bool { return !repo.IsAncestor(ctx, tip, r.tips.trunk) })
	if !lost || accept {
		return nil
	}
	refused := &output.Error{Code: output.Unmet, Kind: "base_changed",
		Message: fmt.Sprintf("GitHub moved stack #%d onto %s, and the old base has commits that %[2]s lacks", r.stack.Number, r.stack.Trunk),
		Hint:    "pass --accept-base-change to rebase onto the new base, dropping those commits from the stack"}
	if !r.io.Interactive {
		return refused
	}
	answer, err := r.ask(refused.Message+"; drop them from the stack? [y/N] ", refused.Hint)
	if err != nil {
		return err
	}
	if answer = strings.ToLower(answer); answer != "y" && answer != "yes" {
		return &output.Error{Code: output.Usage, Kind: "cancelled", Message: "cancelled"}
	}
	return nil
}

// fetch fetches the trunk and the unmerged branches from the remote, those of
// them that it has.
func (r *restackRun) fetch(ctx context.Context) error {
	names := []string{r.stack.Trunk}
	for _, i := range r.stack.Active() {
		names = append(names, r.stack.Branches[i].Name)
	}
	heads, err := repo.RemoteHeads(ctx, r.remote, names)
	if err != nil {
		return err
	}
	r.remoteHeads = heads
	args := []string{"fetch", "--quiet", "--no-tags", r.remote}
	for _, name := range names {
		if head, ok := heads[name]; ok {
			args = append(args, "+refs/heads/"+name+":refs/remotes/"+r.remote+"/"+name)
			if !r.dryRun {
				continue
			}
			if _, err := repo.Rev(ctx, head); err != nil {
				r.unfetched = append(r.unfetched, name)
			}
		}
	}
	if len(r.unfetched) > 0 {
		fmt.Fprintf(r.io.Err, "warning: %s has commits of %s that are not fetched here, so this plan goes by the last fetch; "+
			"run `git fetch %[1]s` first for the exact one\n", r.remote, strings.Join(r.unfetched, ", "))
	}
	if len(args) == 4 {
		return nil
	}
	_, err = r.git(ctx, args...)
	return err
}

// setTrunk finds the commit of the trunk to rebase onto. That is the
// remote's, once fetched, and the local trunk is to follow it when it can.
func (r *restackRun) setTrunk(ctx context.Context, fetched bool) error {
	trunk := r.stack.Trunk
	local, localErr := repo.Rev(ctx, "refs/heads/"+trunk)
	if localErr == nil {
		r.tips.trunkBefore = append(r.tips.trunkBefore, local)
	}
	tracking := "refs/remotes/" + r.remote + "/" + trunk
	remote, remoteErr := repo.Rev(ctx, tracking)
	if _, onRemote := r.remoteHeads[trunk]; !fetched || !onRemote || remoteErr != nil {
		if localErr != nil {
			return &output.Error{Code: output.Usage, Kind: "no_trunk",
				Message: fmt.Sprintf("there is no branch %q here, nor on %s", trunk, r.remote),
				Hint:    "fetch it, or check the stack out again"}
		}
		r.tips.trunk, r.tips.trunkName = local, trunk
		return nil
	}
	r.tips.trunk, r.tips.trunkName = remote, trunk
	switch {
	case localErr != nil:
		r.forward = func(ctx context.Context) error {
			_, err := r.git(ctx, "branch", "--track", trunk, tracking)
			return err
		}
	case local == remote:
	case repo.IsAncestor(ctx, local, remote):
		r.forward = func(ctx context.Context) error { return r.forwardTrunk(ctx, local, remote) }
	case repo.IsAncestor(ctx, remote, local):
		r.tips.trunk = local
	default:
		r.tips.trunkName = r.remote + "/" + trunk
		fmt.Fprintf(r.io.Err, "warning: %s and %s have each got commits that the other lacks; rebasing onto %[2]s, and %[1]s stays as it is\n",
			trunk, r.tips.trunkName)
	}
	return nil
}

// forwardTrunk moves the local trunk on from from to to, the remote's.
func (r *restackRun) forwardTrunk(ctx context.Context, from, to string) error {
	trunk := r.stack.Trunk
	if r.current == trunk {
		if _, err := r.git(ctx, "merge", "--ff-only", "--quiet", to); err == nil {
			return nil
		}
	} else {
		dir, err := repo.WorktreeOf(ctx, trunk)
		if err != nil {
			return err
		}
		if dir == "" {
			_, err = r.git(ctx, "update-ref", "-m", "ghm stack: fast-forward", "refs/heads/"+trunk, to, from)
			return err
		}
	}
	r.tips.trunkName = r.remote + "/" + trunk
	fmt.Fprintf(r.io.Err, "warning: could not move %s on to %s, which the rebase goes onto; %[1]s stays as it is\n", trunk, r.tips.trunkName)
	return nil
}

// takeRemote decides, for each unmerged branch that the remote has, whether
// it takes the remote's commits: when the remote has it moved on, or, unless
// the branch had the remote's commit once and rewrote it, when the remote has
// the changes of its own commits in other commits, as after GitHub rebased it.
// When both have changes that the other lacks, strict refuses, and otherwise
// the branch stays as it is.
func (r *restackRun) takeRemote(ctx context.Context, strict bool) error {
	for _, i := range r.stack.Active() {
		name := r.stack.Branches[i].Name
		local, ok := r.tips.now[name]
		remote, onRemote := r.remoteHeads[name]
		if !ok || !onRemote || local == remote || repo.IsAncestor(ctx, remote, local) {
			continue
		}
		if _, err := repo.Rev(ctx, remote); err != nil {
			// --dry-run has not fetched it.
			continue
		}
		// A branch that once had the remote's commit has rewritten it here.
		take := repo.IsAncestor(ctx, local, remote)
		if !take && !repo.BranchHad(ctx, name, local, remote) {
			from, err := boundary(ctx, r.stack, i, r.tips)
			if err != nil {
				return err
			}
			mine, err := repo.HasOwnWork(ctx, remote, local, from)
			if err != nil {
				return err
			}
			theirs, err := repo.HasOwnWork(ctx, local, remote, r.tips.trunk)
			if err != nil {
				return err
			}
			if mine && theirs {
				diverged := &output.Error{Code: output.Unmet, Kind: "branch_diverged",
					Message: fmt.Sprintf("%s and %s/%[1]s have each got changes that the other lacks", name, r.remote),
					Hint:    fmt.Sprintf("take in the remote's with `git pull --rebase %s %s` on that branch, and run this again", r.remote, name),
					Extra:   map[string]any{"branch": name}}
				if strict {
					return diverged
				}
				fmt.Fprintf(r.io.Err, "warning: %s; the local branch stays as it is\n", diverged.Message)
				continue
			}
			take = !mine
		}
		if take {
			r.tips.now[name] = remote
			r.pulled = append(r.pulled, name)
		}
	}
	return nil
}

// rangeFor is the positions of the branches to rebase, from lo to hi: around
// anchor for --upstack and --downstack, and above the lowest branch for
// --no-trunk. A branch in a merge queue stays as it is, with those below it.
func (r *restackRun) rangeFor(anchor string, f rebaseFlags) (int, int) {
	s := r.stack
	lo, hi := 0, len(s.Branches)-1
	if i := s.Index(anchor); i >= 0 {
		if f.downstack {
			hi = i
		}
		if f.upstack {
			lo = i
		}
	}
	for i, b := range s.Branches {
		if !b.Merged && r.tips.prs[b.Name].IsInMergeQueue {
			lo = max(lo, i+1)
		}
	}
	if active := s.Active(); f.noTrunk && len(active) > 0 {
		lo = max(lo, active[0]+1)
	}
	return lo, hi
}

// restack rebases the branches from lo to hi, and keeps the stack.
func (r *restackRun) restack(ctx context.Context, lo, hi int) (restacked, error) {
	plan, err := planRestack(ctx, r.stack, lo, hi, r.tips)
	if err != nil {
		return restacked{}, err
	}
	note := rebaseNote{Branch: r.current, Trunk: r.trunk, TrunkAt: r.tips.trunk, Merged: r.merged}
	for _, m := range plan.moves {
		note.Moves = append(note.Moves, [2]string{m.branch, r.tips.now[m.branch]})
	}
	if len(plan.moves) > 0 {
		if err := r.movable(ctx, plan); err != nil {
			return restacked{}, err
		}
	}
	if r.forward != nil {
		if err := r.forward(ctx); err != nil {
			return restacked{}, err
		}
	}
	if len(plan.moves) > 0 {
		if err := r.runRestack(ctx, plan, note); err != nil {
			return restacked{}, err
		}
		if r.dryRun {
			var planned restacked
			for _, m := range plan.moves {
				planned.rebased = append(planned.rebased, m.branch)
			}
			return planned, nil
		}
	} else if r.dryRun {
		r.idle = "every branch of the stack is on the one below it"
		return restacked{}, nil
	}
	done, err := r.finishRestack(ctx, r.stack.Branches[0].Name, note)
	done.pulled = r.pulled
	return done, err
}

// movable refuses a rebase that git would refuse, or that would change the
// files of another worktree.
func (r *restackRun) movable(ctx context.Context, plan restack) error {
	if clean, err := repo.Clean(ctx); err != nil {
		return err
	} else if !clean {
		return &output.Error{Code: output.Unmet, Kind: "uncommitted_changes", Message: "there are uncommitted changes here",
			Hint: "commit or stash them, and run the same command again"}
	}
	worktrees, err := repo.Worktrees(ctx)
	if err != nil {
		return err
	}
	for _, m := range plan.moves {
		if i := slices.IndexFunc(worktrees, func(w repo.Worktree) bool { return w.Branch == m.branch }); i >= 0 && m.branch != r.current {
			return &output.Error{Code: output.Unmet, Kind: "checked_out_elsewhere",
				Message: fmt.Sprintf("branch %q is checked out in the worktree %s", m.branch, worktrees[i].Dir),
				Hint:    "switch that worktree to another branch, and run the same command again",
				Extra:   map[string]any{"branch": m.branch, "worktree": worktrees[i].Dir}}
		}
	}
	return nil
}
