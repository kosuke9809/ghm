package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
	"github.com/kosuke9809/ghm/internal/stack"
)

func newStackCheckout(a *app) *cobra.Command {
	var printPath bool
	cmd := &cobra.Command{
		Use:   "checkout {<stack-number> | <pr-number> | <pr-url> | <branch>}",
		Short: "Check out a stack by stack number, pull request or branch",
		Long: "Switch to a branch of a stack. A branch of a local stack needs nothing from GitHub. Otherwise ghm finds the " +
			"stack on GitHub by its number, by the number or URL of one of its pull requests, or by a branch with a pull " +
			"request in it. It fetches the branches, makes the local ones that are missing, records the stack, and switches " +
			"to the branch of that pull request, or for a stack number to the top unmerged one. A local stack with the same " +
			"branches, or with GitHub's more on top, takes GitHub's number and branches. With --print-path, print only the " +
			"path of the worktree that has the branch, switching this one when none has it.\n\n" +
			"Exits 9 when the local stack and GitHub's diverge, or another worktree has the branch (without --print-path); 5 " +
			"when nothing matches.",
		Example: "  ghm stack checkout 7\n  ghm stack checkout https://github.com/owner/repo/pull/42\n" +
			"  ghm stack checkout feature-auth\n  cd \"$(ghm stack checkout 42 --print-path)\"",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
	}
	out := output.BindObject(cmd, stackCheckoutFields)
	cmd.Flags().BoolVar(&printPath, "print-path", false, "Print only the path of the worktree that has the branch")
	cmd.MarkFlagsMutuallyExclusive("print-path", "json")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		done, err := a.checkoutStack(cmd.Context(), args[0], printPath)
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return nil
		case printPath:
			fmt.Fprintln(a.io.Out, done.worktree)
		case out.JSON():
			return out.Print(a.io, done)
		default:
			fmt.Fprint(a.io.Out, done)
		}
		return nil
	}
	return cmd
}

type stackCheckedOut struct {
	stack   stack.Stack
	branch  string
	created []string
	// imported is how many branches of the stack on GitHub the local stack
	// took in.
	imported int
	worktree string
}

var stackCheckoutFields = []output.Field[stackCheckedOut]{
	{Name: "branch", Get: func(d stackCheckedOut) any { return d.branch }},
	{Name: "number", Get: func(d stackCheckedOut) any { return stackNumber(d.stack) }},
	{Name: "trunk", Get: func(d stackCheckedOut) any { return d.stack.Trunk }},
	{Name: "branches", Get: func(d stackCheckedOut) any { return d.stack.Names() }},
	{Name: "created", Get: func(d stackCheckedOut) any { return append([]string{}, d.created...) }},
	{Name: "worktree", Get: func(d stackCheckedOut) any { return d.worktree }},
}

func (d stackCheckedOut) String() string {
	var b strings.Builder
	if d.imported > 0 {
		fmt.Fprintf(&b, "took %d %s of stack #%d from GitHub\n", d.imported, plural(d.imported, "branch", "branches"), d.stack.Number)
	}
	if len(d.created) > 0 {
		fmt.Fprintf(&b, "made the %s %s\n", plural(len(d.created), "branch", "branches"), strings.Join(d.created, ", "))
	}
	fmt.Fprintf(&b, "on %s in the stack %s\n", d.branch, stackName(&d.stack))
	return b.String()
}

func (a *app) checkoutStack(ctx context.Context, arg string, printPath bool) (stackCheckedOut, error) {
	store, err := openStacks(ctx)
	if err != nil {
		return stackCheckedOut{}, err
	}
	f, err := store.Read()
	if err != nil {
		return stackCheckedOut{}, err
	}
	r, isRef, err := parseRef(arg, "pull")
	if err != nil {
		return stackCheckedOut{}, err
	}
	if !isRef {
		if s, err := f.Of(arg); err == nil {
			return a.switchInStack(ctx, s, arg, printPath)
		} else if !errors.Is(err, stack.ErrNoStack) {
			_, err = stackOf(f, arg)
			return stackCheckedOut{}, err
		}
	}
	base, c, err := a.baseClient(ctx, r.base)
	if err != nil {
		return stackCheckedOut{}, err
	}
	api := ghclient.NewConditional(c, requestTimeout)
	api.APIVersion = asyncMergeVersion
	var found *github.PullRequestStackMinimal
	var target string
	if isRef && r.base == (repo.Repo{}) {
		// Stacks and pull requests take their numbers from one series.
		if found, err = getStack(ctx, api, base, r.number); err != nil {
			return stackCheckedOut{}, err
		}
		target = topUnmerged(found)
	}
	switch {
	case found != nil:
	case isRef:
		if s, i := f.WithPullRequest(r.number); s != nil {
			return a.switchInStack(ctx, s, s.Branches[i].Name, printPath)
		}
		found, target, err = stackOfPR(ctx, api, base, r.number)
		if err == nil && found == nil && r.base == (repo.Repo{}) {
			if s := f.Holding(arg); s != nil {
				return a.switchInStack(ctx, s, arg, printPath)
			}
		}
	default:
		var number int
		if number, err = prForBranch(ctx, c, base, arg, ""); err == nil {
			found, target, err = stackOfPR(ctx, api, base, number)
		}
	}
	if err != nil {
		return stackCheckedOut{}, err
	}
	if found == nil {
		return stackCheckedOut{}, &output.Error{Code: output.NotFound, Kind: "not_found",
			Message: fmt.Sprintf("no local stack has %s, and no stack on GitHub has it either", arg),
			Hint:    "pass the number of a stack, or of a pull request in one, or the branch of one"}
	}
	return a.importStack(ctx, store, base, found, target, printPath)
}

// getStack is stack n of base, or nil when there is none.
func getStack(ctx context.Context, api *ghclient.Conditional, base repo.Repo, n int) (*github.PullRequestStackMinimal, error) {
	var s github.PullRequestStackMinimal
	err := api.Get(ctx, fmt.Sprintf("repos/%s/stacks/%d", base, n), &s)
	if isStatus(err, http.StatusNotFound) {
		return nil, nil
	}
	return &s, err
}

// stackOfPR is the stack of base that has pull request n, or nil, and the
// branch of the pull request.
func stackOfPR(ctx context.Context, api *ghclient.Conditional, base repo.Repo, n int) (*github.PullRequestStackMinimal, string, error) {
	var stacks []*github.PullRequestStackMinimal
	err := api.Get(ctx, fmt.Sprintf("repos/%s/stacks?pull_request=%d", base, n), &stacks)
	if isStatus(err, http.StatusNotFound) {
		return nil, "", stacksUnavailable(base)
	}
	if err != nil || len(stacks) == 0 {
		return nil, "", err
	}
	for _, pr := range stacks[0].PullRequests {
		if pr.Number == n {
			return stacks[0], pr.Head.Ref, nil
		}
	}
	return nil, "", fmt.Errorf("GitHub lists stack #%d for pull request #%d, which it does not hold", stacks[0].Number, n)
}

func stacksUnavailable(base repo.Repo) error {
	return &output.Error{Code: output.Unmet, Kind: "stacks_unavailable", Message: fmt.Sprintf("%s has no stacks of pull requests", base),
		Hint: "stacked pull requests are not available for this repository"}
}

// topUnmerged is the branch of the top pull request of s that is not merged,
// or of the top one when all are.
func topUnmerged(s *github.PullRequestStackMinimal) string {
	if s == nil || len(s.PullRequests) == 0 {
		return ""
	}
	for _, pr := range slices.Backward(s.PullRequests) {
		if pr.MergedAt == nil {
			return pr.Head.Ref
		}
	}
	return s.PullRequests[len(s.PullRequests)-1].Head.Ref
}

// switchInStack switches to branch of the local stack s. For its trunk, that is
// the bottom unmerged branch.
func (a *app) switchInStack(ctx context.Context, s *stack.Stack, branch string, printPath bool) (stackCheckedOut, error) {
	if s.Index(branch) < 0 && len(s.Branches) > 0 {
		branch = s.Branches[0].Name
		if active := s.Active(); len(active) > 0 {
			branch = s.Branches[active[0]].Name
		}
	}
	done := stackCheckedOut{stack: *s, branch: branch}
	dir, elsewhere, err := a.moveTo(ctx, branch)
	if err == nil && elsewhere && !printPath {
		err = checkedOutElsewhere(branch, dir)
	}
	done.worktree = dir
	return done, err
}

// importStack brings the stack remote of base into the local stacks: it
// fetches its branches, makes the local ones that are missing, records them
// with their pull requests, and switches to target.
func (a *app) importStack(ctx context.Context, store stack.Store, base repo.Repo, remote *github.PullRequestStackMinimal, target string, printPath bool) (stackCheckedOut, error) {
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return stackCheckedOut{}, err
	}
	name := remoteFor(remotes, base)
	if name == "" {
		return stackCheckedOut{}, &output.Error{Code: output.Usage, Kind: "no_remote",
			Message: fmt.Sprintf("no remote of this clone points at %s, which has stack #%d", base, remote.Number),
			Hint:    "add one with `git remote add`"}
	}
	if current, _ := repo.CurrentBranch(ctx); !printPath && current != target {
		if dir, err := repo.WorktreeOf(ctx, target); err != nil {
			return stackCheckedOut{}, err
		} else if dir != "" {
			return stackCheckedOut{}, checkedOutElsewhere(target, dir)
		}
	}
	trunk := remote.GetBase().Ref
	heads := make([]string, len(remote.PullRequests))
	refspecs := []string{"+refs/heads/" + trunk + ":refs/remotes/" + name + "/" + trunk}
	for i, pr := range remote.PullRequests {
		heads[i] = pr.Head.Ref
		if !repo.ValidBranch(ctx, pr.Head.Ref) {
			return stackCheckedOut{}, fmt.Errorf("GitHub gave the invalid branch name %q", pr.Head.Ref)
		}
		if pr.State == "open" {
			refspecs = append(refspecs, "+refs/heads/"+pr.Head.Ref+":refs/remotes/"+name+"/"+pr.Head.Ref)
		}
	}
	if _, err := a.git(ctx, append([]string{"fetch", "--quiet", "--no-tags", name}, refspecs...)...); err != nil {
		return stackCheckedOut{}, err
	}
	var done stackCheckedOut
	err = a.changeStacks(ctx, store, func(f *stack.File) error {
		done = stackCheckedOut{branch: target}
		var s *stack.Stack
		if i := slices.IndexFunc(heads, func(h string) bool { return f.Holding(h) != nil }); i >= 0 {
			s = f.Holding(heads[i])
		} else {
			f.Stacks = append(f.Stacks, stack.Stack{Trunk: trunk})
			s = &f.Stacks[len(f.Stacks)-1]
		}
		if rel := stack.Compare(s.Names(), heads); rel == stack.Diverged {
			return &output.Error{Code: output.Unmet, Kind: "stack_diverged",
				Message: fmt.Sprintf("the local stack %s and stack #%d on GitHub, %s ← %s, have each got branches that the other lacks",
					stackName(s), remote.Number, trunk, strings.Join(heads, " ← ")),
				Hint:  "check out a branch of the local stack by its name, or make the local stack match GitHub's",
				Extra: map[string]any{"local": s.Names(), "remote": heads}}
		}
		if s.Trunk != trunk {
			fmt.Fprintf(a.io.Err, "warning: stack #%d is on %s on GitHub, and on %s here\n", remote.Number, trunk, s.Trunk)
		}
		if _, err := repo.Rev(ctx, "refs/heads/"+s.Trunk); err != nil && s.Trunk == trunk {
			if _, err := a.git(ctx, "branch", "--track", trunk, "refs/remotes/"+name+"/"+trunk); err != nil {
				return err
			}
		}
		for i, pr := range remote.PullRequests {
			if i < len(s.Branches) {
				s.Branches[i].PullRequest, s.Branches[i].Merged = pr.Number, pr.MergedAt != nil
				continue
			}
			if f.Holding(pr.Head.Ref) != nil {
				return alreadyStacked(pr.Head.Ref)
			}
			if _, err := repo.Rev(ctx, "refs/heads/"+pr.Head.Ref); err != nil && pr.State == "open" {
				if _, err := a.git(ctx, "branch", "--track", pr.Head.Ref, "refs/remotes/"+name+"/"+pr.Head.Ref); err != nil {
					return err
				}
				done.created = append(done.created, pr.Head.Ref)
			}
			s.Branches = append(s.Branches, stack.Branch{Name: pr.Head.Ref, PullRequest: pr.Number, Merged: pr.MergedAt != nil})
			done.imported++
		}
		s.Number = remote.Number
		recordBases(ctx, s)
		done.stack = *s
		return nil
	})
	if err != nil {
		return done, err
	}
	dir, elsewhere, err := a.moveTo(ctx, target)
	if err == nil && elsewhere && !printPath {
		err = checkedOutElsewhere(target, dir)
	}
	done.worktree = dir
	return done, err
}

// recordBases records the base of each unmerged branch of s that has none:
// where it forks from the branch below.
func recordBases(ctx context.Context, s *stack.Stack) {
	for i := range s.Branches {
		b := &s.Branches[i]
		if b.Base != "" || b.Merged {
			continue
		}
		below, err1 := repo.Rev(ctx, "refs/heads/"+s.Below(i))
		tip, err2 := repo.Rev(ctx, "refs/heads/"+b.Name)
		if err1 == nil && err2 == nil {
			b.Base, _ = repo.MergeBase(ctx, below, tip)
		}
	}
}
