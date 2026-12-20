package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/config"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

func newPRSync(a *app) *cobra.Command {
	s := &baseSync{app: a}
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Take the base branch into the current branch's pull request, locally",
		Long: "Fetch the base branch of the current branch's pull request and merge it into your branch, or with --rebase put " +
			"your commits on top of it. pr.sync: rebase in the config makes --rebase the default, and --rebase=false merges then. " +
			"Nothing is pushed without --push. git logs in by itself; ghm gives it no credential. To have GitHub do it without " +
			"your clone, use `ghm pr update-branch`.\n\n" +
			"On a conflict ghm stops with exit 7 and lists the files, which stay in the working tree for you to resolve. " +
			"Edit them, `git add` them, and run ghm pr sync again, with --push to push. It commits the merge or goes on with " +
			"the rebase that it stopped in. Doing that yourself with git first works too.\n\n" +
			"--push sends the branch to the pull request. After a rebase it uses --force-with-lease with the commit that the " +
			"pull request was at, and only when your branch had that commit before.\n\n" +
			"ghm changes nothing and exits 9 when uncommitted changes or files that git does not track, ignored ones too, are " +
			"in the way; when the pull request has commits that your branch lacks; when another operation is in progress; " +
			"and for a closed pull request or one in a GitHub stack. --dry-run does not fetch, so it cannot tell whether a " +
			"conflict will come.",
		Example: "  ghm pr sync\n" +
			"  ghm pr sync --push\n" +
			"  ghm pr sync --rebase --push\n" +
			"  ghm pr sync --rebase --push --dry-run\n" +
			"  ghm pr sync --json action,headRefOid,pushed",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
	}
	out := output.BindObject(cmd, syncedFields)
	cmd.Flags().BoolVar(&s.rebase, "rebase", false, "Put the branch's commits on top of the base branch instead of merging it (default: pr.sync from the config)")
	cmd.Flags().BoolVar(&s.push, "push", false, "Push the branch to the pull request afterwards")
	_ = cmd.Flags().SetAnnotation("push", categoryKey, []string{categoryRemoteWrite})
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		done, err := s.run(cmd.Context(), cmd.Flags().Changed("rebase"))
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return nil
		case out.JSON():
			return out.Print(a.io, done)
		}
		fmt.Fprintln(a.io.Out, done)
		return nil
	}
	return cmd
}

// baseSync is one run of pr sync.
type baseSync struct {
	*app
	rebase, push bool
	root, branch string
	base         repo.Repo
	remotes      []repo.Remote
	pr           syncPR
	// baseRef names the base branch as git last fetched it.
	baseRef string
}

type syncPR struct {
	Number                               int
	URL, State                           string
	HeadRefName, HeadRefOid, BaseRefName string
	HeadRepository                       *struct{ Name string }
	HeadRepositoryOwner                  *login
	HeadRef                              *gitRef
	BaseRef                              gitRef
	Stack                                *struct {
		Number      int
		BaseRefName string
	}
}

type gitRef struct{ Target struct{ Oid string } }

const prSyncQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$number){` +
	`number url state headRefName headRefOid headRef{target{oid}} headRepository{name} headRepositoryOwner{login} baseRefName baseRef{target{oid}} ` +
	`stack{number baseRefName}}}}`

const (
	merged  action = "merged"
	rebased action = "rebased"
)

// synced is the branch after a run. previous is where it was before, when it
// moved.
type synced struct {
	pr                           syncPR
	branch, base, head, previous string
	action                       action
	pushed                       bool
}

var syncedFields = []output.Field[synced]{
	{Name: "number", Get: func(d synced) any { return d.pr.Number }},
	{Name: "url", Get: func(d synced) any { return d.pr.URL }},
	{Name: "branch", Get: func(d synced) any { return d.branch }},
	{Name: "action", Get: func(d synced) any { return d.action }},
	{Name: "baseRefName", Get: func(d synced) any { return d.pr.BaseRefName }},
	{Name: "baseRefOid", Get: func(d synced) any { return d.base }},
	{Name: "headRefOid", Get: func(d synced) any { return d.head }},
	{Name: "previousOid", Get: func(d synced) any { return d.previous }},
	{Name: "pushed", Get: func(d synced) any { return d.pushed }},
}

func (d synced) String() string {
	var s string
	switch d.action {
	case merged:
		s = fmt.Sprintf("merged %s into %s, now at %.7s", d.pr.BaseRefName, d.branch, d.head)
	case rebased:
		s = fmt.Sprintf("rebased %s on %s, now at %.7s\nit was at %s; `git branch <name> %[4]s` gets those commits back", d.branch, d.pr.BaseRefName, d.head, d.previous)
	default:
		s = fmt.Sprintf("%s has all of %s already", d.branch, d.pr.BaseRefName)
	}
	switch {
	case d.pushed:
		s += "\npushed to " + d.pr.URL
	case d.head != d.pr.HeadRefOid:
		s += "\nnot pushed; `ghm pr sync --push` does that"
	}
	return s
}

func (s *baseSync) run(ctx context.Context, modeGiven bool) (synced, error) {
	op, err := s.prepare(ctx, modeGiven)
	if err != nil {
		return synced{}, err
	}
	before, err := repo.Rev(ctx, "refs/heads/"+s.branch)
	if err != nil {
		return synced{}, err
	}
	base, err := s.fetchBase(ctx)
	if err != nil {
		return synced{}, err
	}
	done := synced{pr: s.pr, branch: s.branch, base: base, action: unchanged}
	if op.Name != "" {
		if err := s.finish(ctx, op); err != nil {
			return synced{}, err
		}
		done.action = s.outcome()
	}
	if err := s.checkHead(ctx, before); err != nil {
		return synced{}, err
	}
	// --dry-run has not finished op, so HEAD does not have what that takes in.
	if planned := s.dryRun && op.Name != ""; !planned && !repo.IsAncestor(ctx, base, "HEAD") {
		if err := s.takeIn(ctx, base); err != nil {
			return synced{}, err
		}
		done.action = s.outcome()
	}
	if done.head, err = repo.Rev(ctx, "HEAD"); err != nil {
		return synced{}, err
	}
	if done.action != unchanged {
		done.previous = before
	}
	if s.push && (done.action != unchanged || done.head != s.pr.HeadRefOid) {
		done.pushed = true
		err = s.pushHead(ctx)
	}
	return done, err
}

func (s *baseSync) outcome() action {
	if s.rebase {
		return rebased
	}
	return merged
}

// prepare finds the pull request of the branch that the worktree is on, or is
// rebasing, and refuses what pr sync cannot take the base into. It returns the
// merge or rebase that it has to finish first. A rebase in progress decides
// s.rebase.
func (s *baseSync) prepare(ctx context.Context, modeGiven bool) (repo.Operation, error) {
	var err error
	if s.root, err = repo.Root(ctx); err != nil {
		return repo.Operation{}, err
	}
	op, err := repo.InProgress(ctx)
	if err != nil {
		return op, err
	}
	if op.Name != "" && op.Name != "merge" && !op.Ours {
		// An interactive rebase can stop for edits that are still to come.
		return op, inProgress("a "+op.Name+" that pr sync did not start is in progress here", op)
	}
	others := 0
	if op.Name == "rebase" {
		s.branch, s.rebase = op.Branch, true
	} else {
		if !modeGiven {
			cfg, err := config.Load(s.root)
			if err != nil {
				return op, err
			}
			s.rebase = cfg.PR.Sync == "rebase"
		}
		s.branch, err = repo.CurrentBranch(ctx)
		if errors.Is(err, repo.ErrDetachedHead) {
			return op, &output.Error{Code: output.Usage, Kind: "detached_head", Message: err.Error(),
				Hint: "check out the pull request's branch, such as with `ghm pr checkout <number>`"}
		}
		if err != nil {
			return op, err
		}
		others = 1
	}
	worktrees, err := repo.Worktrees(ctx)
	if err != nil {
		return op, err
	}
	if dirs := slices.DeleteFunc(worktrees, func(w repo.Worktree) bool { return w.Branch != s.branch }); len(dirs) > others {
		return op, &output.Error{Code: output.Unmet, Kind: "checked_out_elsewhere",
			Message: fmt.Sprintf("branch %q is checked out in more than one worktree, so moving it would change the files of another", s.branch),
			Hint:    "switch the other worktree to another branch; `git worktree list` shows them",
			Extra:   map[string]any{"branch": s.branch}}
	}
	return op, s.findPR(ctx)
}

func inProgress(message string, op repo.Operation) error {
	return &output.Error{Code: output.Unmet, Kind: "operation_in_progress", Message: message,
		Hint:  fmt.Sprintf("finish it, or undo it with `%s`, and run the same command again", op.Undo()),
		Extra: map[string]any{"operation": op.Name}}
}

func (s *baseSync) findPR(ctx context.Context) error {
	base, c, err := s.baseClient(ctx, repo.Repo{})
	if err != nil {
		return err
	}
	s.base = base
	if s.remotes, err = repo.Remotes(ctx); err != nil {
		return err
	}
	number, err := prForCurrentBranch(ctx, c, base, s.branch)
	if err != nil {
		return err
	}
	var data struct {
		Repository struct{ PullRequest syncPR }
	}
	if err := ghclient.GraphQL(ctx, c, prSyncQuery, prTarget{base, c, number}.vars(), &data); err != nil {
		return err
	}
	s.pr = data.Repository.PullRequest
	if s.pr.HeadRef != nil {
		// headRefOid lags a push by some seconds, and the branch does not.
		s.pr.HeadRefOid = s.pr.HeadRef.Target.Oid
	}
	s.log.Repo, s.log.Target, s.log.Result.URL = base.String(), "#"+strconv.Itoa(number), s.pr.URL
	for _, name := range []string{s.pr.BaseRefName, s.pr.HeadRefName} {
		if !repo.ValidRef(ctx, "refs/heads/"+name) {
			return fmt.Errorf("GitHub gave the invalid branch name %q", name)
		}
	}
	if s.pr.State != "OPEN" {
		return &output.Error{Code: output.Unmet, Kind: "not_open",
			Message: fmt.Sprintf("pull request #%d for %s is %s", number, s.branch, strings.ToLower(s.pr.State)),
			Hint:    "open a new pull request for the branch, or take the base branch in with git",
			Extra:   map[string]any{"number": number, "state": s.pr.State}}
	}
	if stack := s.pr.Stack; stack != nil {
		from := remoteFor(s.remotes, s.base)
		if from == "" {
			from = "<remote>"
		}
		return &output.Error{Code: output.Unmet, Kind: "in_stack",
			Message: fmt.Sprintf("pull request #%d is in GitHub stack #%d, whose branches have to move together", number, stack.Number),
			Hint: fmt.Sprintf("ghm cannot sync a stack yet. On the stack's top branch, run `git fetch %s` and `%s`, "+
				"then push each of its branches with --force-with-lease; or use `gh stack sync`",
				from, shellLine("git", "rebase", "--update-refs", from+"/"+stack.BaseRefName)),
			Extra: map[string]any{"number": number, "stack": stack.Number}}
	}
	return nil
}

// fetchBase fetches the base branch and returns its commit. With --dry-run the
// commit is the one GitHub told.
func (s *baseSync) fetchBase(ctx context.Context) (string, error) {
	from, refspec := remoteOrURL(ctx, s.remotes, s.base, s.base), "refs/heads/"+s.pr.BaseRefName
	s.baseRef = "FETCH_HEAD"
	if remoteFor(s.remotes, s.base) != "" {
		s.baseRef = "refs/remotes/" + from + "/" + s.pr.BaseRefName
		refspec = "+" + refspec + ":" + s.baseRef
	}
	if _, err := s.git(ctx, "fetch", "--quiet", "--no-tags", from, refspec); err != nil || s.dryRun {
		return s.pr.BaseRef.Target.Oid, err
	}
	return repo.Rev(ctx, s.baseRef)
}

// finish goes on with op once its conflicts are resolved: it commits the merge,
// or continues the rebase, as the user can also do before running pr sync.
func (s *baseSync) finish(ctx context.Context, op repo.Operation) error {
	if op.Name == "merge" && !repo.IsAncestor(ctx, op.Merging, s.baseRef) {
		return inProgress(fmt.Sprintf("a merge of something other than %s is in progress here", s.pr.BaseRefName), op)
	}
	unmerged, marked, err := repo.ConflictedFiles(ctx, s.root)
	if err != nil {
		return err
	}
	if len(unmerged)+len(marked) > 0 {
		return s.conflict(op, unmerged, marked)
	}
	if op.Name == "merge" {
		s.rebase = false
		return s.step(ctx, "commit", "--no-edit", "--cleanup=strip")
	}
	return s.step(ctx, "rebase", "--continue")
}

// takeIn merges base into the branch, or rebases the branch on it. The flags
// and -c undo what git config can say about it, such as stashing the
// uncommitted changes or moving other branches.
func (s *baseSync) takeIn(ctx context.Context, base string) error {
	if lost, err := repo.Overwritten(ctx, s.root, base, s.rebase); err != nil && !s.dryRun {
		return err
	} else if len(lost) > 0 {
		return &output.Error{Code: output.Unmet, Kind: "files_in_the_way",
			Message: fmt.Sprintf("git does not track these files here, and %s would overwrite them: %s", s.pr.BaseRefName, pathList(lost)),
			Hint:    "nothing was changed; move them away, and run the same command again",
			Extra:   map[string]any{"files": lost}}
	}
	if s.rebase {
		return s.step(ctx, "-c", "rebase.updateRefs=false", "rebase", "--merge", "--no-autostash", base)
	}
	return s.step(ctx, "merge", "--ff", "--commit", "--no-squash", "--no-autostash",
		"-m", fmt.Sprintf("Merge branch '%s' into %s", s.pr.BaseRefName, s.branch), base)
}

// step runs a git command that moves the branch, and explains why it stopped.
func (s *baseSync) step(ctx context.Context, args ...string) error {
	message, err := s.git(ctx, args...)
	if err == nil {
		return nil
	}
	op, opErr := repo.InProgress(ctx)
	if op.Name == "rebase" {
		opErr = errors.Join(opErr, repo.MarkRebase(ctx))
	}
	if opErr != nil {
		return errors.Join(err, opErr)
	}
	unmerged, _, filesErr := repo.ConflictedFiles(ctx, s.root)
	switch {
	case filesErr != nil:
		return errors.Join(err, filesErr)
	case len(unmerged) > 0:
		return s.conflict(op, unmerged, nil)
	case op.Name != "":
		// A hook refused the commit, or git's rerere resolved every conflict.
		return &output.Error{Code: output.Unmet, Kind: "not_committed", Message: message,
			Hint:  fmt.Sprintf("no conflict is left; check what git says and the staged files, and run the same command again, or undo it with `%s`", op.Undo()),
			Extra: map[string]any{"operation": op.Name}}
	}
	return &output.Error{Code: output.Unmet, Kind: "sync_refused", Message: message,
		Hint: "commit or stash what is in the way, and run the same command again"}
}

func (s *baseSync) conflict(op repo.Operation, unmerged, marked []string) error {
	verb, next := "merging "+s.pr.BaseRefName+" into "+s.branch, "git commit"
	if op.Name == "rebase" {
		verb, next = "rebasing "+s.branch+" on "+s.pr.BaseRefName, "git rebase --continue"
	}
	e := &output.Error{Code: output.Conflict, Kind: "conflict",
		Message: fmt.Sprintf("%s stopped; resolve the conflicts in %s", verb, pathList(unmerged)),
		Hint: fmt.Sprintf("edit the files, `git add` them, and run the same command again, with --push to push; "+
			"or undo it with `%s`", op.Undo()),
		Extra: map[string]any{"files": append(slices.Clone(unmerged), marked...), "operation": op.Name,
			"number": s.pr.Number, "branch": s.branch, "baseRefName": s.pr.BaseRefName}}
	if len(unmerged) == 0 {
		e.Message = fmt.Sprintf("%s stopped, and there are still conflict markers in %s", verb, pathList(marked))
		e.Hint = fmt.Sprintf("resolve them, `git add` the files, and run the same command again; "+
			"if the lines belong there, run `%s` yourself first", next)
	}
	return e
}

// checkHead refuses a branch that never had the pull request's commits, since
// a push of it could only fail or lose them. before is where the branch was
// when the run started.
func (s *baseSync) checkHead(ctx context.Context, before string) error {
	if repo.IsAncestor(ctx, s.pr.HeadRefOid, "HEAD") {
		return nil
	}
	extra := map[string]any{"number": s.pr.Number, "branch": s.branch, "headRefOid": s.pr.HeadRefOid}
	if !repo.BranchHad(ctx, s.branch, before, s.pr.HeadRefOid) {
		from, owner := "<remote>", "ghost"
		if head, ok := s.headRepo(); ok {
			from, owner = remoteOrURL(ctx, s.remotes, s.base, head), head.Owner
		}
		return &output.Error{Code: output.Unmet, Kind: "behind",
			Message: fmt.Sprintf("pull request #%d, from %s:%s, has commits that your branch %s lacks", s.pr.Number, owner, s.pr.HeadRefName, s.branch),
			Hint: fmt.Sprintf("run `%s` first, unless that is another branch of the same name",
				shellLine("git", "pull", from, s.pr.HeadRefName)),
			Extra: extra}
	}
	if s.push && !s.rebase {
		return &output.Error{Code: output.Unmet, Kind: "rewritten",
			Message: fmt.Sprintf("your branch %s no longer has the commits that pull request #%d has, so only a forced push can send it", s.branch, s.pr.Number),
			Hint:    "if you rebased or amended them, pass --rebase to push with --force-with-lease",
			Extra:   extra}
	}
	return nil
}

func (s *baseSync) headRepo() (repo.Repo, bool) {
	if s.pr.HeadRepository == nil || s.pr.HeadRepositoryOwner == nil {
		return repo.Repo{}, false
	}
	return repo.Repo{Host: s.base.Host, Owner: s.pr.HeadRepositoryOwner.Login, Name: s.pr.HeadRepository.Name}, true
}

// pushHead pushes the branch to the pull request. Only after a rebase does it
// replace commits there, and then only the ones that checkHead knows.
func (s *baseSync) pushHead(ctx context.Context) error {
	head, ok := s.headRepo()
	if !ok {
		return &output.Error{Code: output.Unmet, Kind: "push_failed",
			Message: fmt.Sprintf("the repository that pull request #%d is from is deleted, so there is nowhere to push", s.pr.Number)}
	}
	ref := "refs/heads/" + s.pr.HeadRefName
	args := []string{"push", "--quiet"}
	if s.rebase {
		args = append(args, "--force-with-lease="+ref+":"+s.pr.HeadRefOid)
	}
	s.wrote = !s.dryRun
	message, err := s.git(ctx, append(args, remoteOrURL(ctx, s.remotes, s.base, head), "refs/heads/"+s.branch+":"+ref)...)
	if err != nil {
		return &output.Error{Code: output.Unmet, Kind: "push_failed", Message: message,
			Hint: fmt.Sprintf("%s has all of %s locally, but is not pushed; run the same command again once that is solved", s.branch, s.pr.BaseRefName)}
	}
	return nil
}

// pathList names files on one line. A name that could break the line, or
// control the terminal, is quoted.
func pathList(paths []string) string {
	shown := make([]string, len(paths))
	for i, p := range paths {
		if shown[i] = p; strings.ContainsFunc(p, func(r rune) bool { return !unicode.IsPrint(r) || r == ',' }) {
			shown[i] = strconv.Quote(p)
		}
	}
	return strings.Join(shown, ", ")
}
