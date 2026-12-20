package commands

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

func newPRCheckout(a *app) *cobra.Command {
	c := &checkout{app: a}
	cmd := &cobra.Command{
		Use:   "checkout {<number> | <url> | <branch>}",
		Short: "Check out a pull request in the local repository",
		Long: "Fetch a pull request with git and switch to a local branch for it, set up so that git pull, git push and " +
			"ghm's other commands go to the pull request. It works for a pull request from a fork too, even a deleted one. " +
			"git logs in by itself; ghm gives it no credential.\n\n" +
			"The local branch has the name of the pull request's branch, or OWNER/NAME when a fork's branch is named like " +
			"the default branch. A branch that exists already only moves forward. When it has commits of its own and the " +
			"pull request has others, or when it follows another branch or pull request, ghm leaves it as it is and exits 9. " +
			"--force resets it to the pull request, and says how to get its commits back.\n\n" +
			"Uncommitted changes are never overwritten, with --force or without, and neither are ignored files: when they " +
			"are in the way, ghm changes nothing and exits 9. --dry-run does not fetch, so it cannot tell that.",
		Example: "  ghm pr checkout 123\n" +
			"  ghm pr checkout https://github.com/owner/repo/pull/123\n" +
			"  ghm pr checkout 123 --branch review-123\n" +
			"  ghm pr checkout 123 --detach\n" +
			"  ghm pr checkout 123 --dry-run\n" +
			"  ghm pr checkout 123 --json branch --jq .branch",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
	}
	out := output.BindObject(cmd, checkoutFields)
	cmd.Flags().StringVarP(&c.branch, "branch", "b", "", "Local branch `name` to use (default: the pull request's branch name)")
	cmd.Flags().BoolVar(&c.detach, "detach", false, "Check out the pull request's commit without a branch")
	cmd.Flags().BoolVarP(&c.force, "force", "f", false, "Reset an existing local branch to the pull request, whatever it has and follows")
	cmd.MarkFlagsMutuallyExclusive("branch", "detach")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		done, err := c.run(cmd.Context(), args[0])
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return c.printPlan(out.JSON())
		case out.JSON():
			return out.Print(a.io, done)
		}
		fmt.Fprintf(a.io.Out, "checked out pull request #%d %s\n", done.number, done)
		return nil
	}
	return cmd
}

// checkout is one run of pr checkout.
type checkout struct {
	*app
	branch        string
	detach, force bool
	// plan is the git commands --dry-run kept from running.
	plan [][]string
}

// checkoutPR is the pull request to check out. HeadRef is nil once its branch
// is deleted, and HeadRepository once its fork is.
type checkoutPR struct {
	Number                                 int
	HeadRefName, HeadRefOid                string
	HeadRef                                *struct{ Name string }
	HeadRepository                         *struct{ Name string }
	HeadRepositoryOwner                    *login
	IsCrossRepository, MaintainerCanModify bool
}

const prCheckoutQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){defaultBranchRef{name} ` +
	`pullRequest(number:$number){number headRefName headRefOid headRef{name} headRepository{name} headRepositoryOwner{login} ` +
	`isCrossRepository maintainerCanModify}}}`

func (pr checkoutPR) headRepo() (repo.Repo, bool) {
	if pr.HeadRepository == nil || pr.HeadRepositoryOwner == nil {
		return repo.Repo{}, false
	}
	return repo.Repo{Host: "github.com", Owner: pr.HeadRepositoryOwner.Login, Name: pr.HeadRepository.Name}, true
}

func (pr checkoutPR) branchRef() string { return "refs/heads/" + pr.HeadRefName }

// pullRef is the ref that GitHub keeps in the base repository for the pull
// request's head, even when its branch or fork is gone.
func (pr checkoutPR) pullRef() string { return fmt.Sprintf("refs/pull/%d/head", pr.Number) }

// source is where git fetches a pull request's head from.
type source struct {
	remote, refspec string
	// fetched names the commit once it is fetched.
	fetched string
	// track is what a local branch for the pull request pulls and pushes.
	track repo.BranchConfig
}

func (c *checkout) source(ctx context.Context, base repo.Repo, remotes []repo.Remote, pr checkoutPR) source {
	baseRemote := remoteFor(remotes, base)
	from := baseRemote
	if from == "" {
		if gh := repo.GitHubRemotes(remotes); len(gh) > 0 {
			baseRemote = gh[0].Name
		}
		from = repo.CloneURL(ctx, baseRemote, base)
	}
	src := source{remote: from, refspec: pr.pullRef(), fetched: "FETCH_HEAD", track: tracking(from, pr.pullRef())}
	head, exists := pr.headRepo()
	if c.detach || !exists || pr.HeadRef == nil {
		return src
	}
	if name := remoteFor(remotes, head); name != "" {
		ref := "refs/remotes/" + name + "/" + pr.HeadRefName
		return source{remote: name, refspec: "+" + pr.branchRef() + ":" + ref, fetched: ref, track: tracking(name, pr.branchRef())}
	}
	if pr.MaintainerCanModify || !pr.IsCrossRepository {
		src.track = tracking(repo.CloneURL(ctx, baseRemote, head), pr.branchRef())
	}
	return src
}

// tracking sets pushRemote too, or else remote.pushDefault would send a push
// elsewhere.
func tracking(remote, merge string) repo.BranchConfig {
	return repo.BranchConfig{Remote: remote, PushRemote: remote, Merge: merge}
}

// remoteFor is the name of the remote that points at r, or "".
func remoteFor(remotes []repo.Remote, r repo.Repo) string {
	for _, remote := range repo.GitHubRemotes(remotes) {
		if remote.Is(r) {
			return remote.Name
		}
	}
	return ""
}

// action is what a checkout did to the local branch.
type action string

const (
	created   action = "created"
	updated   action = "updated"
	unchanged action = "unchanged"
	ahead     action = "ahead"
	reset     action = "reset"
	detached  action = "detached"
)

type checkedOut struct {
	number                              int
	headRefName, head, branch, previous string
	action                              action
}

var checkoutFields = []output.Field[checkedOut]{
	{Name: "number", Get: func(d checkedOut) any { return d.number }},
	{Name: "headRefName", Get: func(d checkedOut) any { return d.headRefName }},
	{Name: "headRefOid", Get: func(d checkedOut) any { return d.head }},
	{Name: "branch", Get: func(d checkedOut) any { return d.branch }},
	{Name: "action", Get: func(d checkedOut) any { return d.action }},
	{Name: "previousOid", Get: func(d checkedOut) any { return d.previous }},
}

func (d checkedOut) String() string {
	switch d.action {
	case detached:
		return fmt.Sprintf("at %.7s, on no branch", d.head)
	case created:
		return fmt.Sprintf("on new branch %s at %.7s", d.branch, d.head)
	case updated:
		return fmt.Sprintf("on %s, moved forward from %.7s to %.7s", d.branch, d.previous, d.head)
	case ahead:
		return fmt.Sprintf("on %s, which has commits the pull request lacks", d.branch)
	case reset:
		return fmt.Sprintf("on %s, reset to %.7s\nit was at %s; `git branch <name> %[3]s` gets those commits back", d.branch, d.head, d.previous)
	}
	return fmt.Sprintf("on %s at %.7s", d.branch, d.head)
}

func (c *checkout) run(ctx context.Context, arg string) (checkedOut, error) {
	if _, err := repo.Root(ctx); errors.Is(err, repo.ErrNotGitRepository) {
		return checkedOut{}, &output.Error{Code: output.Usage, Kind: "not_git_repository",
			Message: "not inside a git repository, so there is nowhere to check out the pull request",
			Hint:    "clone the repository with git, and run ghm there"}
	} else if err != nil {
		return checkedOut{}, err
	}
	t, err := c.resolvePR(ctx, arg)
	if err != nil {
		return checkedOut{}, err
	}
	var data struct {
		Repository struct {
			DefaultBranchRef struct{ Name string }
			PullRequest      checkoutPR
		}
	}
	if err := ghclient.GraphQL(ctx, t.client, prCheckoutQuery, t.vars(), &data); err != nil {
		return checkedOut{}, err
	}
	pr := data.Repository.PullRequest
	if !repo.ValidRef(ctx, pr.branchRef()) {
		return checkedOut{}, fmt.Errorf("GitHub gave the invalid branch name %q", pr.HeadRefName)
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return checkedOut{}, err
	}
	src := c.source(ctx, t.base, remotes, pr)
	if c.detach {
		return c.checkOutDetached(ctx, src, pr)
	}
	b, err := c.localBranch(ctx, t.base, remotes, pr, data.Repository.DefaultBranchRef.Name)
	if err != nil {
		return checkedOut{}, err
	}
	return c.checkOutBranch(ctx, src, pr, b)
}

func (c *checkout) checkOutDetached(ctx context.Context, src source, pr checkoutPR) (checkedOut, error) {
	head, err := c.fetch(ctx, src, pr)
	if err != nil {
		return checkedOut{}, err
	}
	err = c.switchTo(ctx, "", head, "--detach", head)
	return checkedOut{number: pr.Number, headRefName: pr.HeadRefName, head: head, action: detached}, err
}

// localBranch is the local branch to check out. sha is "" when it does not
// exist.
type localBranch struct {
	name, sha string
	current   bool
	config    repo.BranchConfig
	// forPR reports whether config already follows the pull request.
	forPR bool
	// upstream is what config follows, for a person to read.
	upstream string
}

func (c *checkout) localBranch(ctx context.Context, base repo.Repo, remotes []repo.Remote, pr checkoutPR, defaultBranch string) (localBranch, error) {
	name := c.branch
	if name == "" {
		name = pr.HeadRefName
	}
	b, err := readLocalBranch(ctx, base, remotes, pr, name)
	if err != nil {
		return localBranch{}, err
	}
	if c.branch == "" && pr.IsCrossRepository && name == defaultBranch && !b.forPR {
		owner := "ghost"
		if pr.HeadRepositoryOwner != nil {
			owner = pr.HeadRepositoryOwner.Login
		}
		b, err = readLocalBranch(ctx, base, remotes, pr, owner+"/"+name)
	}
	return b, err
}

func readLocalBranch(ctx context.Context, base repo.Repo, remotes []repo.Remote, pr checkoutPR, name string) (localBranch, error) {
	if !repo.ValidBranch(ctx, name) {
		return localBranch{}, &output.Error{Code: output.Usage, Kind: "invalid_branch_name",
			Message: fmt.Sprintf("git does not take %q as the name of a local branch", name),
			Hint:    "pass another name with --branch, or pass --detach"}
	}
	b := localBranch{name: name}
	sha, err := repo.Rev(ctx, "refs/heads/"+name)
	if err != nil {
		return b, nil
	}
	b.sha = sha
	current, err := repo.CurrentBranch(ctx)
	if err != nil && !errors.Is(err, repo.ErrDetachedHead) {
		return localBranch{}, err
	}
	b.current = current == name
	if b.config, err = repo.ReadBranchConfig(ctx, name); err != nil {
		return localBranch{}, err
	}
	b.upstream = strings.TrimPrefix(b.config.Merge, "refs/heads/")
	if remote, ok := repo.FindRemote(remotes, b.config.Remote); ok {
		// Not config.Remote, as that can be a URL with a token.
		b.upstream += " of " + remote.Owner + "/" + remote.Repo
		head, exists := pr.headRepo()
		b.forPR = exists && remote.Is(head) && b.config.Merge == pr.branchRef() ||
			remote.Is(base) && b.config.Merge == pr.pullRef()
	}
	return b, nil
}

// followsAnother reports whether b belongs to something other than the pull
// request: it is the local copy of another branch of its name, such as the
// base repository's develop when the pull request is from a fork's develop,
// or pr checkout made it for another pull request. A branch that only tracks
// what it was started from, such as origin/main, does not.
func (b localBranch) followsAnother() bool {
	merge := b.config.Merge
	return !b.forPR && merge != "" &&
		(merge == "refs/heads/"+b.name || strings.HasPrefix(merge, "refs/pull/") || b.config.PushRemote != "")
}

func (c *checkout) checkOutBranch(ctx context.Context, src source, pr checkoutPR, b localBranch) (checkedOut, error) {
	if b.sha != "" && !b.current {
		dir, err := repo.WorktreeOf(ctx, b.name)
		if err != nil {
			return checkedOut{}, err
		}
		if dir != "" {
			return checkedOut{}, &output.Error{Code: output.Unmet, Kind: "checked_out_elsewhere",
				Message: fmt.Sprintf("branch %q is checked out in the worktree %s", b.name, dir),
				Hint:    "work in that worktree, or pass --branch with another name, or --detach",
				Extra:   map[string]any{"branch": b.name, "worktree": dir}}
		}
	}
	head, err := c.fetch(ctx, src, pr)
	if err != nil {
		return checkedOut{}, err
	}
	act, err := c.decide(ctx, pr, b, head)
	if err != nil {
		return checkedOut{}, err
	}
	done := checkedOut{number: pr.Number, headRefName: pr.HeadRefName, head: head, branch: b.name, action: act}
	switch act {
	case created:
		err = c.switchTo(ctx, b.name, head, "-c", b.name, head)
	case updated, reset:
		done.previous = b.sha
		err = c.switchTo(ctx, b.name, head, "-C", b.name, head)
	default:
		if !b.current {
			err = c.switchTo(ctx, b.name, b.sha, "--no-guess", b.name)
		}
	}
	if err != nil {
		return checkedOut{}, err
	}
	return done, c.follow(ctx, b, src.track)
}

// decide picks what to do with b from where it stands to the pull request's
// head. It only moves b forward, unless --force is given.
func (c *checkout) decide(ctx context.Context, pr checkoutPR, b localBranch, head string) (action, error) {
	act, diverged := updated, false
	switch _, missing := repo.Rev(ctx, head); {
	case b.sha == "":
		return created, nil
	case b.sha == head:
		return unchanged, nil
	case missing != nil:
		if !c.force {
			fmt.Fprintf(c.io.Err, "note: --dry-run does not fetch, so it cannot tell whether %s has commits the pull request lacks; "+
				"if it has, the run stops\n", b.name)
		}
	case repo.IsAncestor(ctx, b.sha, head):
	case repo.IsAncestor(ctx, head, b.sha):
		act = ahead
	default:
		diverged = true
	}
	switch {
	case c.force && (diverged || act == ahead):
		act = reset
	case diverged:
		return "", &output.Error{Code: output.Unmet, Kind: "diverged",
			Message: fmt.Sprintf("branch %q and pull request #%d have each got commits that the other lacks", b.name, pr.Number),
			Hint: "pass --branch with another name to keep the branch as it is, or --force to reset it to the pull request; " +
				"or check it out with git, and merge or rebase it",
			Extra: map[string]any{"branch": b.name, "localOid": b.sha, "headRefOid": head}}
	}
	if act == updated && !c.force && b.followsAnother() {
		return "", &output.Error{Code: output.Unmet, Kind: "branch_in_use",
			Message: fmt.Sprintf("branch %q follows %s, not pull request #%d", b.name, b.upstream, pr.Number),
			Hint:    "pass --branch with another name, or --force to give the branch to the pull request",
			Extra:   map[string]any{"branch": b.name}}
	}
	return act, nil
}

// fetch fetches the pull request's head and returns its commit. With
// --dry-run the commit is the one GitHub told.
func (c *checkout) fetch(ctx context.Context, src source, pr checkoutPR) (string, error) {
	if _, err := c.git(ctx, "fetch", "--quiet", "--no-tags", src.remote, src.refspec); err != nil || c.dryRun {
		return pr.HeadRefOid, err
	}
	return repo.Rev(ctx, src.fetched)
}

// switchTo runs git switch, which refuses to overwrite uncommitted changes,
// and here ignored files too. It ends on branch, or on none when that is "",
// at commit.
func (c *checkout) switchTo(ctx context.Context, branch, commit string, args ...string) error {
	_, wasDetached := repo.CurrentBranch(ctx)
	message, err := c.git(ctx, append([]string{"switch", "--no-overwrite-ignore"}, args...)...)
	if err == nil {
		if wasDetached != nil && message != "" {
			// git warns here about commits that are on no branch.
			fmt.Fprintln(c.io.Err, message)
		}
		return nil
	}
	now, _ := repo.CurrentBranch(ctx)
	if at, _ := repo.Rev(ctx, "HEAD"); now == branch && at == commit {
		fmt.Fprintf(c.io.Err, "warning: the checkout is done, but a hook failed: %v\n", err)
		return nil
	}
	return &output.Error{Code: output.Unmet, Kind: "checkout_refused", Message: message,
		Hint: "nothing was changed; commit or stash what is in the way, or finish the operation in progress, then run the same command again"}
}

// follow makes b track the pull request. Without --force it keeps an
// upstream that b has.
func (c *checkout) follow(ctx context.Context, b localBranch, track repo.BranchConfig) error {
	switch {
	case b.forPR:
		return nil
	case b.config.Merge != "" && !c.force:
		fmt.Fprintf(c.io.Err, "warning: branch %s still follows %s, not the pull request; --force changes that\n", b.name, b.upstream)
		return nil
	case b.config.Merge != "":
		fmt.Fprintf(c.io.Err, "note: branch %s followed %s until now\n", b.name, b.upstream)
	}
	// merge goes last, because a branch without it counts as not set up.
	for _, kv := range [][2]string{{"remote", track.Remote}, {"pushRemote", track.PushRemote}, {"merge", track.Merge}} {
		if _, err := c.git(ctx, "config", "branch."+b.name+"."+kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

// git runs a git command that changes the repository, or with --dry-run adds
// it to the plan.
func (c *checkout) git(ctx context.Context, args ...string) (string, error) {
	if c.dryRun {
		c.plan = append(c.plan, append([]string{"git"}, args...))
		return "", nil
	}
	return repo.Run(ctx, args...)
}

type gitOperation struct {
	Command []string `json:"command"`
}

// printPlan prints the plan, as {"operations":[...]} when asJSON is set.
func (c *checkout) printPlan(asJSON bool) error {
	operations := []gitOperation{}
	for _, command := range c.plan {
		operations = append(operations, gitOperation{command})
		if !asJSON {
			quoted := make([]string, len(command))
			for i, arg := range command {
				quoted[i] = shellQuote(arg)
			}
			fmt.Fprintln(c.io.Out, strings.Join(quoted, " "))
		}
	}
	if asJSON {
		return writeJSON(c.io.Out, map[string][]gitOperation{"operations": operations}, "")
	}
	return nil
}

var shellSafe = regexp.MustCompile(`^[\w@%+=:,./-]+$`)

// shellQuote makes s one word for a shell. The name of a pull request's
// branch is its author's choice, and $(...) is a valid one.
func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
