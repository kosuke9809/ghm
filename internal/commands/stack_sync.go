package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
	"github.com/kosuke9809/ghm/internal/stack"
)

type syncFlags struct {
	remote, prefer                    string
	prune, acceptBaseChange, noAtomic bool
}

func newStackSync(a *app) *cobra.Command {
	var f syncFlags
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Take the trunk's changes into the stack, and push every branch",
		Long: "Fetch, check the local stack against the stack on GitHub, move the trunk on, rebase as stack rebase does when " +
			"a branch is not on what is below it, and push every unmerged branch in one atomic push with --force-with-lease. " +
			"It opens no pull request.\n\n" +
			"When GitHub's stack has the local branches and more on top, the local stack takes the rest. When each has " +
			"branches that the other lacks, ask at the terminal whether to take GitHub's, to unstack it on GitHub and keep " +
			"the local one, or to stop; --prefer remote or --prefer local answers without asking.\n\n" +
			"On a conflict every branch is put back as it was; resolve it with `ghm stack rebase`, which stops there. A " +
			"branch whose remote has changes that it lacks is never overwritten.\n\n" +
			"Exits 7 on a conflict; 9 when the stacks diverge without --prefer or a terminal, when the remote has changes " +
			"that a branch lacks, and as stack rebase does.",
		Example:     "  ghm stack sync\n  ghm stack sync --prune\n  ghm stack sync --prefer remote --json",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, syncFields)
	flags := cmd.Flags()
	flags.StringVar(&f.remote, "remote", "", "`name` of the remote to fetch from and push to (default: that of the base repository)")
	flags.BoolVar(&f.prune, "prune", false, "Delete the local branches of merged pull requests")
	flags.BoolVar(&f.acceptBaseChange, "accept-base-change", false, "Rebase onto the base that GitHub moved the stack to, without asking")
	flags.BoolVar(&f.noAtomic, "no-atomic", false, "Push the branches one by one, so that some can fail")
	flags.StringVar(&f.prefer, "prefer", "", "When the stacks diverge, take GitHub's (`remote`), or unstack it there and keep the local one (local)")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if f.prefer != "" && f.prefer != "remote" && f.prefer != "local" {
			return output.UsageError(fmt.Sprintf("invalid --prefer %q", f.prefer), "use remote or local")
		}
		done, err := a.syncStack(cmd.Context(), f)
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

var syncFields = append(slices.Clone(restackFields), []output.Field[restacked]{
	{Name: "pushed", Get: func(d restacked) any { return append([]string{}, d.pushed...) }},
	{Name: "pruned", Get: func(d restacked) any { return append([]string{}, d.pruned...) }},
	{Name: "unstacked", Get: func(d restacked) any { return d.unstacked > 0 }},
}...)

func (a *app) syncStack(ctx context.Context, f syncFlags) (restacked, error) {
	r, err := a.startRestack(ctx, "", f.remote)
	if err != nil {
		return restacked{}, err
	}
	if err := r.readGitHub(ctx, true); err != nil {
		return restacked{}, err
	}
	added, number, err := r.compareGitHub(ctx, f.prefer)
	if err != nil || number > 0 {
		return restacked{stack: *r.stack, unstacked: number, branch: r.current}, err
	}
	r.moveBase(ctx)
	if err := r.fetch(ctx); err != nil {
		return restacked{}, err
	}
	if err := r.takeIn(ctx, added); err != nil {
		return restacked{}, err
	}
	if err := r.settle(ctx, f.acceptBaseChange, true); err != nil {
		return restacked{}, err
	}
	lo, hi := r.rangeFor("", rebaseFlags{})
	done, err := r.restack(ctx, lo, hi)
	if err != nil {
		return done, r.restore(ctx, err)
	}
	if done.pushed, err = r.push(ctx, !f.noAtomic, done.rebased); err != nil {
		return done, err
	}
	if f.prune {
		done.pruned, err = r.prune(ctx)
		if current, _ := repo.CurrentBranch(ctx); current != "" {
			done.branch = current
		}
	}
	return done, err
}

// compareGitHub checks the local stack against its stack on GitHub. When
// GitHub's has the local branches and more on top, the stack takes those, and
// it returns them. When each has branches that the other lacks, prefer says
// which wins: the remote, whose branches the stack takes, returning the new
// ones, or the local one, after it unstacks GitHub's, whose number it returns.
func (r *restackRun) compareGitHub(ctx context.Context, prefer string) ([]string, int, error) {
	if r.github == nil {
		return nil, 0, nil
	}
	var heads, open []string
	merged := map[string]bool{}
	prs := map[string]int{}
	for _, pr := range r.github.PullRequests {
		head := pr.GetHead().GetRef()
		if !repo.ValidBranch(ctx, head) {
			return nil, 0, fmt.Errorf("GitHub gave the invalid branch name %q", head)
		}
		heads = append(heads, head)
		prs[head], merged[head] = pr.Number, pr.MergedAt != nil
		if pr.MergedAt == nil {
			open = append(open, head)
		}
	}
	var local []string
	for i := range r.stack.Branches {
		b := &r.stack.Branches[i]
		if merged[b.Name] && !b.Merged {
			b.Merged = true
			r.merged = append(r.merged, b.Name)
		}
		if n := prs[b.Name]; n > 0 {
			b.PullRequest = n
		}
		if !b.Merged {
			local = append(local, b.Name)
		}
	}
	switch stack.Compare(local, open) {
	case stack.RemoteAhead:
		for _, head := range open[len(local):] {
			r.stack.Branches = append(r.stack.Branches, stack.Branch{Name: head, PullRequest: prs[head]})
		}
		return open[len(local):], 0, nil
	case stack.Diverged:
		break
	default:
		return nil, 0, nil
	}
	diverged := &output.Error{Code: output.Unmet, Kind: "stack_diverged",
		Message: fmt.Sprintf("the local stack %s and stack #%d on GitHub, %s ← %s, have each got branches that the other lacks",
			r.stack, r.stack.Number, output.OneLine(r.github.GetBase().GetRef()), output.OneLine(strings.Join(open, " ← "))),
		Hint:  "pass --prefer remote to take GitHub's stack, or --prefer local to unstack it on GitHub and keep the local one",
		Extra: map[string]any{"local": local, "remote": open}}
	if prefer == "" {
		if !r.io.Interactive {
			return nil, 0, diverged
		}
		answer, err := r.ask(diverged.Message+"\n  1) take GitHub's stack\n  2) unstack it on GitHub, and keep the local one\n  3) stop\nChoose 1, 2 or 3: ",
			diverged.Hint)
		if err != nil {
			return nil, 0, err
		}
		prefer = map[string]string{"1": "remote", "2": "local"}[answer]
	}
	switch prefer {
	case "remote":
		return r.takeGitHubs(heads, prs, merged)
	case "local":
		n, err := r.unstack(ctx)
		return nil, n, err
	}
	return nil, 0, &output.Error{Code: output.Usage, Kind: "cancelled", Message: "cancelled"}
}

// takeGitHubs makes the stack's branches those of GitHub's stack, and returns
// the ones that are new to it.
func (r *restackRun) takeGitHubs(heads []string, prs map[string]int, merged map[string]bool) ([]string, int, error) {
	var branches []stack.Branch
	var added []string
	for _, head := range heads {
		b := stack.Branch{Name: head}
		if i := r.stack.Index(head); i >= 0 {
			b = r.stack.Branches[i]
		} else if !merged[head] {
			added = append(added, head)
		}
		b.PullRequest, b.Merged = prs[head], merged[head]
		branches = append(branches, b)
	}
	if dropped := slices.DeleteFunc(r.stack.Names(), func(name string) bool { return slices.Contains(heads, name) }); len(dropped) > 0 {
		fmt.Fprintf(r.io.Err, "took GitHub's stack; %s %s, out of the stack\n", strings.Join(dropped, ", "),
			plural(len(dropped), "stays as a branch", "stay as branches"))
	}
	r.stack.Branches = branches
	return added, 0, nil
}

// unstack takes the pull requests of the stack out of GitHub's stack, and
// keeps the local stack without its number. GitHub refuses with 409 while
// another change to the stack is going on, so it tries again a few times.
func (r *restackRun) unstack(ctx context.Context) (int, error) {
	base, c, err := r.baseClient(ctx, repo.Repo{})
	if err != nil {
		return 0, err
	}
	number := r.stack.Number
	path := fmt.Sprintf("repos/%s/stacks/%d/unstack", base, number)
	r.log.Repo, r.log.Target = base.String(), fmt.Sprintf("stack #%d", number)
	for attempt := 1; ; attempt++ {
		_, err = r.send(ctx, c, request{Method: http.MethodPost, Path: path,
			Header: http.Header{"X-Github-Api-Version": {asyncMergeVersion}}}, nil)
		if !isStatus(err, http.StatusConflict) || attempt == 3 {
			break
		}
		if err := r.cfg.Clock.Sleep(ctx, time.Second); err != nil {
			return 0, err
		}
	}
	if err != nil && !isStatus(err, http.StatusNotFound) {
		return 0, err
	}
	r.stack.Number = 0
	return number, r.keep(ctx)
}

// keep writes the stack as the run has changed it.
func (r *restackRun) keep(ctx context.Context) error {
	key := r.stack.Names()
	return r.changeStacks(ctx, r.store, func(f *stack.File) error {
		i := slices.IndexFunc(key, func(name string) bool { return f.Holding(name) != nil })
		var s *stack.Stack
		if i >= 0 {
			s = f.Holding(key[i])
		} else if s = f.Numbered(r.stack.Number); s == nil {
			return fmt.Errorf("the stack %s is gone from the local stacks", r.stack)
		}
		for _, b := range r.stack.Branches {
			if other := f.Holding(b.Name); other != nil && other != s {
				return alreadyStacked(b.Name)
			}
		}
		*s = *r.stack
		return nil
	})
}

// takeIn makes local branches, from the remote's, of the branches new to the
// stack, and keeps the stack.
func (r *restackRun) takeIn(ctx context.Context, added []string) error {
	if len(added) == 0 && slices.Equal(r.stack.Names(), r.namesBefore()) {
		return nil
	}
	for _, name := range added {
		if _, err := repo.Rev(ctx, "refs/heads/"+name); err == nil {
			continue
		}
		if _, ok := r.remoteHeads[name]; !ok {
			return &output.Error{Code: output.Unmet, Kind: "missing_branch",
				Message: fmt.Sprintf("branch %q of the stack on GitHub is not on %s", name, r.remote), Hint: "pass the remote that has it with --remote"}
		}
		if _, err := r.git(ctx, "branch", "--track", name, "refs/remotes/"+r.remote+"/"+name); err != nil {
			return err
		}
		r.pulled = append(r.pulled, name)
	}
	if err := r.readTips(ctx); err != nil {
		return err
	}
	recordBases(ctx, r.stack)
	return r.keep(ctx)
}

// namesBefore are the branches of the stack as the store has it.
func (r *restackRun) namesBefore() []string {
	f, err := r.store.Read()
	if err != nil {
		return nil
	}
	for _, name := range r.stack.Names() {
		if s := f.Holding(name); s != nil {
			return s.Names()
		}
	}
	return nil
}

// restore gives up the rebase that err stopped, which puts every branch back,
// and says how to solve it.
func (r *restackRun) restore(ctx context.Context, err error) error {
	stop, ok := errors.AsType[*output.Error](err)
	if op, _ := repo.InProgress(ctx); !ok || op.Name != "rebase" || r.dryRun {
		return err
	}
	if _, abortErr := repo.Run(ctx, "rebase", "--abort"); abortErr != nil {
		return errors.Join(err, abortErr)
	}
	if current, _ := repo.CurrentBranch(ctx); current != r.current {
		if switchErr := r.switchTo(ctx, r.current, "", "--no-guess", r.current); switchErr != nil {
			return errors.Join(err, switchErr)
		}
	}
	branch, _ := stop.Extra["branch"].(string)
	why := "rebasing " + branch + " stopped"
	if files, _ := stop.Extra["files"].([]string); len(files) > 0 {
		why += " at conflicts in " + pathList(files)
	} else if stop.Message != "" {
		why += ": " + stop.Message
	}
	stop.Message = why + "; every branch of the stack is back as it was, and nothing was pushed"
	stop.Hint = "run `ghm stack rebase`, which stops there for you to solve it, and then `ghm stack sync` again"
	return stop
}

// push pushes every unmerged branch that the remote does not have as it is
// here, each only over what the remote had at the fetch. rebased are the
// branches that the rebase moved.
func (r *restackRun) push(ctx context.Context, atomic bool, rebased []string) ([]string, error) {
	args := []string{"push", "--quiet"}
	if atomic {
		args = append(args, "--atomic")
	}
	var refspecs, pushed, logged []string
	for _, i := range r.stack.Active() {
		name := r.stack.Branches[i].Name
		tip, ok := r.tips.now[name]
		if !r.dryRun {
			var err error
			tip, err = repo.Rev(ctx, "refs/heads/"+name)
			ok = err == nil
		}
		// --dry-run has not rebased, so the branches that it would rebase are
		// not yet what it pushes. Nor can it tell whether a branch that it has
		// not fetched takes the remote's commits or goes over them.
		moved := r.dryRun && slices.Contains(rebased, name)
		if !ok || tip == r.remoteHeads[name] && !moved || r.tips.prs[name].IsInMergeQueue || slices.Contains(r.unfetched, name) {
			continue
		}
		args = append(args, "--force-with-lease=refs/heads/"+name+":"+r.remoteHeads[name])
		refspecs = append(refspecs, "refs/heads/"+name+":refs/heads/"+name)
		pushed = append(pushed, name)
		logged = append(logged, name+"@"+tip)
	}
	if len(pushed) == 0 {
		return nil, nil
	}
	r.wrote = !r.dryRun
	if base, err := repo.Base(ctx, r.repo); err == nil {
		r.log.Repo = base.String()
	}
	r.log.Target = strings.Join(logged, " ")
	if message, err := r.git(ctx, append(append(args, r.remote), refspecs...)...); err != nil {
		// The remote can say why it refused, in its own words.
		return nil, &output.Error{Code: output.Unmet, Kind: "push_failed", Message: output.OneLine(message),
			Hint: "the branches are rebased here; run `ghm stack sync` again once that is solved"}
	}
	return pushed, nil
}

// prune deletes the local branches of the stack's merged pull requests, but
// not one that another worktree has. It moves this one off such a branch
// first, to the lowest unmerged branch, or the trunk.
func (r *restackRun) prune(ctx context.Context) ([]string, error) {
	worktrees, err := repo.Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	var pruned []string
	for _, b := range r.stack.Branches {
		if _, err := repo.Rev(ctx, "refs/heads/"+b.Name); err != nil || !b.Merged {
			continue
		}
		current, _ := repo.CurrentBranch(ctx)
		if i := slices.IndexFunc(worktrees, func(w repo.Worktree) bool { return w.Branch == b.Name }); i >= 0 && b.Name != current {
			fmt.Fprintf(r.io.Err, "warning: %s stays, since the worktree %s has it\n", b.Name, worktrees[i].Dir)
			continue
		}
		if b.Name == current {
			to := r.stack.Trunk
			if active := r.stack.Active(); len(active) > 0 {
				to = r.stack.Branches[active[0]].Name
			}
			if err := r.switchTo(ctx, to, "", "--no-guess", to); err != nil {
				return pruned, err
			}
		}
		if _, err := r.git(ctx, "branch", "-D", b.Name); err != nil {
			return pruned, err
		}
		pruned = append(pruned, b.Name)
	}
	return pruned, nil
}
