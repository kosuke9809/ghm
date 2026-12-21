package commands

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
	"github.com/kosuke9809/ghm/internal/stack"
)

func newStack(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "stack",
		Short: "Work with stacks of pull requests",
		Long: "A stack is branches built one on top of the other, each with a pull request into the branch below it, the " +
			"bottom one into the trunk. The commands and their flags are those of gh stack (the gh-stack extension), " +
			"apart from the exit codes and what happens without a terminal.\n\n" +
			"The local stacks are in the ghm directory of the git common directory, so every worktree of the clone sees " +
			"them. One command changes them at a time: another one that is changing them makes a command wait a few " +
			"seconds, and then exit 9 with kind locked.",
	}
	cmd.AddCommand(newStackInit(a), newStackAdd(a), newStackView(a), newStackMove(a, 1), newStackMove(a, -1), newStackCheckout(a), newStackMerge(a),
		newStackSubmit(a), newStackPush(a), newStackUnstack(a), newStackSync(a), newStackRebase(a))
	return cmd
}

// plural is one when n is 1, and many otherwise.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// openStacks is the store of the local stacks of the clone in the current
// directory.
func openStacks(ctx context.Context) (stack.Store, error) {
	dir, err := repo.CommonDir(ctx)
	return stack.Open(dir), err
}

// changeStacks lets change change the local stacks, holding the store's lock,
// and keeps what it leaves unless it fails. With --dry-run it changes nothing,
// and the plan says what it would write.
func (a *app) changeStacks(ctx context.Context, store stack.Store, change func(*stack.File) error) error {
	if a.dryRun {
		f, err := store.Read()
		if err == nil {
			err = change(f)
		}
		if err == nil {
			a.plan = append(a.plan, stacksWrite{File: store.Path(), Stacks: chains(f.Stacks)})
		}
		return err
	}
	err := store.Update(ctx, a.cfg.Clock.Sleep, change)
	if errors.Is(err, stack.ErrLocked) {
		return &output.Error{Code: output.Unmet, Kind: "locked", Message: err.Error(),
			Hint: "run this again when the other command is done"}
	}
	return err
}

// stacksWrite is the write of the local stacks that --dry-run kept back.
type stacksWrite struct {
	File   string   `json:"file"`
	Stacks []string `json:"stacks"`
}

func (w stacksWrite) print(out io.Writer) error {
	if len(w.Stacks) == 0 {
		_, err := fmt.Fprintf(out, "write the stacks to %s: none left\n", w.File)
		return err
	}
	_, err := fmt.Fprintf(out, "write the stacks to %s:\n  %s\n", w.File, strings.Join(w.Stacks, "\n  "))
	return err
}

func chains(stacks []stack.Stack) []string {
	out := make([]string, len(stacks))
	for i := range stacks {
		out[i] = stackName(&stacks[i])
	}
	return out
}

// stackName is s for a person to read, with its number on GitHub once it has
// one.
func stackName(s *stack.Stack) string {
	if s.Number == 0 {
		return s.String()
	}
	return fmt.Sprintf("#%d %s", s.Number, s)
}

// currentStackBranch is the current branch, which is where a stack command
// starts.
func currentStackBranch(ctx context.Context) (string, error) {
	branch, err := repo.CurrentBranch(ctx)
	if errors.Is(err, repo.ErrDetachedHead) {
		return "", &output.Error{Code: output.Usage, Kind: "detached_head", Message: err.Error(),
			Hint: "switch to a branch of the stack"}
	}
	return branch, err
}

// stackOf is the stack that branch is in, or that it is the only trunk of.
func stackOf(f *stack.File, branch string) (*stack.Stack, error) {
	s, err := f.Of(branch)
	if errors.Is(err, stack.ErrNoStack) {
		return nil, &output.Error{Code: output.NotFound, Kind: "not_in_stack", Message: err.Error(),
			Hint: "start a stack with `ghm stack init <branch>`, or check one out with `ghm stack checkout <number>`"}
	}
	if amb, ok := errors.AsType[*stack.AmbiguousError](err); ok {
		return nil, &output.Error{Code: output.Usage, Kind: "ambiguous_stack", Message: err.Error(),
			Hint: "switch to a branch of the stack you mean", Extra: map[string]any{"stacks": chains(amb.Stacks)}}
	}
	return s, err
}

func alreadyStacked(branch string) error {
	return &output.Error{Code: output.Unmet, Kind: "already_stacked", Message: fmt.Sprintf("branch %q is in a stack already", branch),
		Hint: "a branch can be in only one stack; `ghm stack view` on it shows which", Extra: map[string]any{"branch": branch}}
}

// moveTo switches this worktree to branch, unless a worktree has it already.
// It returns the directory of the worktree that has branch then, and whether
// that is another one than this.
func (a *app) moveTo(ctx context.Context, branch string) (dir string, elsewhere bool, err error) {
	if current, _ := repo.CurrentBranch(ctx); current != branch {
		if dir, err := repo.WorktreeOf(ctx, branch); err != nil || dir != "" {
			return dir, true, err
		}
		tip, _ := repo.Rev(ctx, "refs/heads/"+branch)
		if err := a.switchTo(ctx, branch, tip, "--no-guess", branch); err != nil {
			return "", false, err
		}
	}
	dir, err = repo.Root(ctx)
	return dir, false, err
}

func checkedOutElsewhere(branch, dir string) error {
	return &output.Error{Code: output.Unmet, Kind: "checked_out_elsewhere",
		Message: fmt.Sprintf("branch %q is checked out in the worktree %s", branch, dir),
		Hint:    "work in that worktree, or pass --print-path to get its path", Extra: map[string]any{"branch": branch, "worktree": dir}}
}

// ask asks for one line at the terminal. Without one it fails with what to
// pass instead.
func (a *app) ask(question, instead string) (string, error) {
	if !a.io.Interactive {
		return "", output.UsageError("stdin is not a terminal to ask at", instead)
	}
	fmt.Fprint(a.io.Err, question)
	if a.lines == nil {
		a.lines = bufio.NewReader(a.io.In)
	}
	line, err := a.lines.ReadString('\n')
	if err != nil && line == "" {
		// The input ended with no answer, which is not the empty answer.
		fmt.Fprintln(a.io.Err)
		return "", output.UsageError("no answer", instead)
	}
	return strings.TrimSpace(line), nil
}

// baseRemote is the name of the remote of the base repository, or origin
// when that cannot be told.
func (a *app) baseRemote(ctx context.Context) string {
	if base, err := repo.Base(ctx, a.repo); err == nil {
		remotes, _ := repo.Remotes(ctx)
		if name := remoteFor(remotes, base); name != "" {
			return name
		}
	}
	return "origin"
}

// defaultBranch is the default branch as git knows it, as gh stack init
// tells it: the HEAD of remote when the last fetch saw one, else main or
// master when there is such a branch, else "".
func defaultBranch(ctx context.Context, remote string) string {
	if head := repo.RemoteHead(ctx, remote); head != "" {
		return head
	}
	for _, name := range []string{"main", "master"} {
		if _, err := repo.Rev(ctx, "refs/heads/"+name); err == nil {
			return name
		}
	}
	return ""
}

// trunkTip is the commit of the trunk. When the clone has the trunk only on
// remote, it makes a local branch that follows it there, as gh stack does.
func (a *app) trunkTip(ctx context.Context, trunk, remote string) (string, error) {
	if tip, err := repo.Rev(ctx, "refs/heads/"+trunk); err == nil {
		return tip, nil
	}
	ref := "refs/remotes/" + remote + "/" + trunk
	tip, err := repo.Rev(ctx, ref)
	if err != nil {
		return "", &output.Error{Code: output.Usage, Kind: "no_trunk",
			Message: fmt.Sprintf("there is no branch %q here, nor on %s as git last fetched it", trunk, remote),
			Hint:    "fetch it, or pass another trunk with --base"}
	}
	_, err = a.git(ctx, "branch", "--track", trunk, ref)
	return tip, err
}

// rerereOn turns on git rerere in the repository's own config, as gh stack
// does, so that a rebase of the stack replays how a conflict was resolved
// before. It reports whether it changed anything.
func (a *app) rerereOn(ctx context.Context) (bool, error) {
	if on, err := repo.ConfigBool(ctx, "rerere.enabled"); on || err != nil {
		return false, err
	}
	for _, key := range []string{"rerere.enabled", "rerere.autoupdate"} {
		if _, err := a.git(ctx, "config", "--local", key, "true"); err != nil {
			return false, err
		}
	}
	return true, nil
}

const rerereNote = "turned on git rerere in this repository's config (rerere.enabled, rerere.autoupdate), " +
	"so that rebases of the stack reuse how a conflict was resolved"

func newStackInit(a *app) *cobra.Command {
	var base string
	cmd := &cobra.Command{
		Use:   "init [<branch>...]",
		Short: "Start a stack of branches",
		Long: "Start a stack with the branches given, bottom first, on the trunk, and switch to the top one. A branch that " +
			"exists is taken as it is. One that does not is made from the branch below it, the bottom one from the trunk. " +
			"The trunk is --base, or else the default branch as git last fetched it from the base repository. When another " +
			"worktree has the top branch, this one stays where it is, and the result names that worktree. Without a branch, " +
			"ask for one at the terminal.\n\n" +
			"It also turns on git rerere in the repository's own config, as gh stack init does, so that rebases of the " +
			"stack reuse how a conflict was resolved, and says so.\n\n" +
			"Exits 9 when a branch is in a stack already.",
		Example:     "  ghm stack init auth\n  ghm stack init auth api ui\n  ghm stack init --base develop auth",
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
	}
	out := output.BindObject(cmd, initFields)
	cmd.Flags().StringVarP(&base, "base", "b", "", "Trunk `branch` of the stack (default: the default branch)")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		done, err := a.initStack(cmd.Context(), base, args)
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return nil
		case out.JSON():
			return out.Print(a.io, done)
		}
		fmt.Fprintf(a.io.Out, "started the stack %s\n", &done.stack)
		if len(done.created) > 0 {
			fmt.Fprintf(a.io.Out, "made the %s %s\n", plural(len(done.created), "branch", "branches"), strings.Join(done.created, ", "))
		}
		fmt.Fprintln(a.io.Out, done.where())
		if done.rerere {
			fmt.Fprintln(a.io.Out, rerereNote)
		}
		return nil
	}
	return cmd
}

type initialized struct {
	stack     stack.Stack
	created   []string
	worktree  string
	elsewhere bool
	rerere    bool
}

func (d initialized) top() string { return d.stack.Branches[len(d.stack.Branches)-1].Name }

func (d initialized) where() string {
	if d.elsewhere {
		return fmt.Sprintf("%s, the top of the stack, is checked out in the worktree %s", d.top(), d.worktree)
	}
	return fmt.Sprintf("on %s, the top of the stack", d.top())
}

var initFields = []output.Field[initialized]{
	{Name: "trunk", Get: func(d initialized) any { return d.stack.Trunk }},
	{Name: "branches", Get: func(d initialized) any { return d.stack.Names() }},
	{Name: "created", Get: func(d initialized) any { return append([]string{}, d.created...) }},
	{Name: "branch", Get: func(d initialized) any { return d.top() }},
	{Name: "worktree", Get: func(d initialized) any { return d.worktree }},
	{Name: "rerereEnabled", Get: func(d initialized) any { return d.rerere }},
}

func (a *app) initStack(ctx context.Context, trunk string, names []string) (initialized, error) {
	store, err := openStacks(ctx)
	if err != nil {
		return initialized{}, err
	}
	current, _ := repo.CurrentBranch(ctx)
	remote := a.baseRemote(ctx)
	if trunk == "" {
		if trunk = defaultBranch(ctx, remote); trunk == "" {
			return initialized{}, output.UsageError("cannot tell the default branch, which is the trunk without --base",
				"pass the trunk with --base, or fetch the base repository so that git knows its HEAD")
		}
	}
	if len(names) == 0 {
		if names, err = a.askFirstBranch(current, trunk); err != nil {
			return initialized{}, err
		}
	}
	for i, name := range names {
		switch {
		case !repo.ValidBranch(ctx, name):
			return initialized{}, output.UsageError(fmt.Sprintf("git does not take %q as the name of a branch", name), "")
		case name == trunk:
			return initialized{}, output.UsageError(fmt.Sprintf("%s is the trunk, which is under the stack and not in it", name),
				"pass the trunk with --base, and the branches on top of it as arguments")
		case slices.Contains(names[:i], name):
			return initialized{}, output.UsageError(fmt.Sprintf("branch %q is given twice", name), "")
		}
	}
	var done initialized
	err = a.changeStacks(ctx, store, func(f *stack.File) error {
		done = initialized{}
		for _, name := range names {
			if f.Holding(name) != nil {
				return alreadyStacked(name)
			}
		}
		below, err := a.trunkTip(ctx, trunk, remote)
		if err != nil {
			return err
		}
		done.stack.Trunk = trunk
		parent := trunk
		for _, name := range names {
			b := stack.Branch{Name: name, Base: below}
			if tip, err := repo.Rev(ctx, "refs/heads/"+name); err != nil {
				if _, err := a.git(ctx, "branch", "--no-track", name, parent); err != nil {
					return err
				}
				done.created = append(done.created, name)
			} else {
				if b.Base, err = repo.MergeBase(ctx, below, tip); err != nil {
					return err
				}
				below = tip
			}
			done.stack.Branches = append(done.stack.Branches, b)
			parent = name
		}
		if done.rerere, err = a.rerereOn(ctx); err != nil {
			return err
		}
		if done.worktree, done.elsewhere, err = a.moveTo(ctx, done.top()); err != nil {
			return err
		}
		return f.Add(done.stack)
	})
	return done, err
}

// askFirstBranch asks for the name of the bottom branch, which is the current
// branch when the answer is empty.
func (a *app) askFirstBranch(current, trunk string) ([]string, error) {
	question := "Name of the first branch of the stack: "
	if current != "" && current != trunk {
		question = fmt.Sprintf("Name of the first branch of the stack (empty for %s): ", current)
	}
	name, err := a.ask(question, "pass the branches of the stack, bottom first")
	if name == "" && err == nil {
		if current == "" || current == trunk {
			return nil, output.UsageError("no branch name given", "")
		}
		name = current
	}
	return []string{name}, err
}

type addFlags struct {
	all, update bool
	message     string
}

func newStackAdd(a *app) *cobra.Command {
	var flags addFlags
	cmd := &cobra.Command{
		Use:   "add [<branch>]",
		Short: "Add a branch on top of the stack",
		Long: "Make a branch at the current commit, put it on top of the stack, and switch to it. Run it on the top branch. A " +
			"branch that exists and is in no stack is put on top as it is, and when another worktree has it, this one stays " +
			"where it is. Without a branch name or -m, ask for one at the terminal.\n\n" +
			"With -m, commit what is staged on the new branch, and without a branch name make one from the date and the " +
			"message, like 03-24-add_login. -A stages every change first, untracked files too; -u only changes to tracked " +
			"files. When the top branch has no commits of its own yet, the commit goes there and no branch is added.\n\n" +
			"Exits 9 off the top branch, or with nothing to commit.",
		Example:     "  ghm stack add api\n  ghm stack add -Am \"Add login endpoint\"\n  ghm stack add -um \"Fix auth bug\" auth-fix",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
	}
	out := output.BindObject(cmd, addFields)
	cmd.Flags().BoolVarP(&flags.all, "all", "A", false, "Stage all changes, untracked files too; needs -m")
	cmd.Flags().BoolVarP(&flags.update, "update", "u", false, "Stage changes to tracked files only; needs -m")
	cmd.Flags().StringVarP(&flags.message, "message", "m", "", "Commit what is staged with this `message` first")
	cmd.MarkFlagsMutuallyExclusive("all", "update")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		done, err := a.addToStack(cmd.Context(), optionalArg(args), flags)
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

// addAction is what stack add did.
type addAction string

const (
	addCreated   addAction = "created"
	addAdopted   addAction = "adopted"
	addCommitted addAction = "committed"
)

type added struct {
	action   addAction
	branch   string
	position int
	commit   string
	worktree string
	// elsewhere reports whether worktree is another one than this.
	elsewhere bool
}

var addFields = []output.Field[added]{
	{Name: "action", Get: func(d added) any { return d.action }},
	{Name: "branch", Get: func(d added) any { return d.branch }},
	{Name: "commit", Get: func(d added) any { return d.commit }},
	{Name: "worktree", Get: func(d added) any { return d.worktree }},
}

func (d added) String() string {
	var s string
	switch d.action {
	case addCommitted:
		s = fmt.Sprintf("committed %.7s on %s, which had no commits of its own yet; run `ghm stack add` again for the next branch", d.commit, d.branch)
	case addAdopted:
		s = fmt.Sprintf("put %s on top of the stack, as branch %d", d.branch, d.position)
	default:
		s = fmt.Sprintf("made %s on top of the stack, as branch %d", d.branch, d.position)
	}
	if d.action != addCommitted && d.commit != "" {
		s += fmt.Sprintf(", with the commit %.7s", d.commit)
	}
	if d.elsewhere {
		s += "\nit is checked out in the worktree " + d.worktree
	}
	return s
}

func (a *app) addToStack(ctx context.Context, name string, flags addFlags) (added, error) {
	if (flags.all || flags.update) && flags.message == "" {
		return added{}, output.UsageError("-A and -u stage changes for a commit, so they need -m", "add -m with the commit message")
	}
	store, err := openStacks(ctx)
	if err != nil {
		return added{}, err
	}
	current, err := currentStackBranch(ctx)
	if err != nil {
		return added{}, err
	}
	var done added
	err = a.changeStacks(ctx, store, func(f *stack.File) error {
		s, err := stackOf(f, current)
		if err != nil {
			return err
		}
		top := len(s.Branches) - 1
		switch {
		case len(s.Active()) == 0:
			return &output.Error{Code: output.Unmet, Kind: "stack_merged", Message: fmt.Sprintf("every branch of the stack %s is merged", s),
				Hint: "start a new stack with `ghm stack init <branch>`"}
		case s.Index(current) != top:
			return &output.Error{Code: output.Unmet, Kind: "not_on_top",
				Message: fmt.Sprintf("%s is not the top of the stack %s", current, s),
				Hint:    fmt.Sprintf("switch to %s, the top, and run this again", s.Branches[top].Name)}
		}
		currentTip, err := repo.Rev(ctx, "HEAD")
		if err != nil {
			return err
		}
		if belowTip, _ := repo.Rev(ctx, "refs/heads/"+s.Below(top)); flags.message != "" && belowTip == currentTip {
			done = added{action: addCommitted, branch: current, position: top + 1}
			done.worktree, err = repo.Root(ctx)
			if err == nil {
				err = a.stage(ctx, flags)
			}
			return err
		}
		if name == "" && flags.message != "" {
			name = dateSlug(a.cfg.Clock.Now(), flags.message)
		}
		if name == "" {
			if name, err = a.ask("Name of the new branch: ", "pass the branch name, or -m"); err != nil {
				return err
			}
		}
		if !repo.ValidBranch(ctx, name) {
			return output.UsageError(fmt.Sprintf("git does not take %q as the name of a branch", name), "")
		}
		if name == s.Trunk {
			return output.UsageError(fmt.Sprintf("%s is the trunk of the stack", name), "pass the name of a new branch")
		}
		if f.Holding(name) != nil {
			return alreadyStacked(name)
		}
		done = added{action: addCreated, branch: name, position: top + 2}
		b := stack.Branch{Name: name, Base: currentTip}
		tip, missing := repo.Rev(ctx, "refs/heads/"+name)
		if missing == nil {
			done.action = addAdopted
			if done.worktree, err = repo.WorktreeOf(ctx, name); err != nil {
				return err
			}
			if done.elsewhere = done.worktree != ""; done.elsewhere && flags.message != "" {
				return checkedOutElsewhere(name, done.worktree)
			}
			if b.Base, err = repo.MergeBase(ctx, currentTip, tip); err != nil {
				return err
			}
		}
		if err := a.stage(ctx, flags); err != nil {
			return err
		}
		switch {
		case done.action == addCreated:
			err = a.switchTo(ctx, name, currentTip, "-c", name)
		case !done.elsewhere:
			err = a.switchTo(ctx, name, tip, "--no-guess", name)
		}
		if err == nil && !done.elsewhere {
			done.worktree, err = repo.Root(ctx)
		}
		s.Branches = append(s.Branches, b)
		return err
	})
	if err != nil || flags.message == "" {
		return done, err
	}
	// The commit comes after the stack is kept, so that a hook that refuses it
	// leaves the branch on the stack, where it is.
	if _, err := a.git(ctx, "commit", "--quiet", "-m", flags.message); err != nil || a.dryRun {
		return done, err
	}
	done.commit, err = repo.Rev(ctx, "HEAD")
	return done, err
}

// stage stages what -A or -u asks for, and makes sure that there is something
// to commit, before anything else changes.
func (a *app) stage(ctx context.Context, flags addFlags) error {
	if flags.message == "" {
		return nil
	}
	var err error
	switch {
	case flags.all:
		_, err = a.git(ctx, "add", "--all")
	case flags.update:
		_, err = a.git(ctx, "add", "--update")
	}
	if err != nil || a.dryRun && (flags.all || flags.update) {
		return err
	}
	if staged, err := repo.HasStaged(ctx); err != nil || staged {
		return err
	}
	hint := "stage changes with git add, or pass -A or -u"
	if flags.all || flags.update {
		hint = "change a file first, or leave out -m to add a branch without a commit"
	}
	return &output.Error{Code: output.Unmet, Kind: "nothing_to_commit", Message: "nothing is staged to commit", Hint: hint}
}

var (
	slugDropped   = regexp.MustCompile(`[^a-z0-9-]+`)
	slugSeparated = regexp.MustCompile(`[-_]{2,}`)
)

// dateSlug is the branch name that gh stack add makes from a commit message:
// the month and day, then the message in lowercase letters, digits and
// hyphens, with an underscore for anything else, as in 03-24-add_login.
func dateSlug(now time.Time, message string) string {
	s := slugDropped.ReplaceAllString(strings.ToLower(message), "_")
	s = slugSeparated.ReplaceAllStringFunc(s, func(run string) string {
		if strings.Contains(run, "-") {
			return "-"
		}
		return "_"
	})
	s = strings.Trim(s, "-_")
	if len(s) > 30 {
		s = s[:30]
		if i := strings.LastIndex(s, "_"); i > 0 {
			s = s[:i]
		}
		s = strings.Trim(s, "-_")
	}
	if s == "" {
		return now.Format("01-02")
	}
	return now.Format("01-02") + "-" + s
}

func newStackMove(a *app, delta int) *cobra.Command {
	name, way, end := "up", "away from the trunk", "top"
	if delta < 0 {
		name, way, end = "down", "toward the trunk", "bottom"
	}
	var printPath bool
	cmd := &cobra.Command{
		Use:   name + " [<n>]",
		Short: fmt.Sprintf("Move %s the stack, %s", name, way),
		Long: fmt.Sprintf("Switch to the branch n branches %s the stack, %s (default 1), skipping merged branches. ", name, way) +
			fmt.Sprintf("At the %s it stays, and says so. From the trunk, up goes to the bottom branch. ", end) +
			"With --print-path, print only the path of the worktree that has the branch, switching this one when none has it.\n\n" +
			"Exits 9 when another worktree has the branch, without --print-path.",
		Example:     fmt.Sprintf("  ghm stack %s\n  ghm stack %[1]s 2\n  cd \"$(ghm stack %[1]s --print-path)\"", name),
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
	}
	out := output.BindObject(cmd, movedFields)
	cmd.Flags().BoolVar(&printPath, "print-path", false, "Print only the path of the worktree that has the branch")
	cmd.MarkFlagsMutuallyExclusive("print-path", "json")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		n := 1
		if len(args) > 0 {
			var err error
			if n, err = strconv.Atoi(args[0]); err != nil || n < 1 {
				return output.UsageError(fmt.Sprintf("%q is not a number of branches", args[0]), "pass a whole number from 1 up")
			}
		}
		done, err := a.moveInStack(cmd.Context(), n*delta, printPath)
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
			fmt.Fprintln(a.io.Out, done)
		}
		return nil
	}
	return cmd
}

type moved struct {
	branch string
	// moved is how many branches up the stack the branch is from the one
	// before, down when it is negative.
	moved    int
	skipped  int
	worktree string
	end      string
}

var movedFields = []output.Field[moved]{
	{Name: "branch", Get: func(d moved) any { return d.branch }},
	{Name: "moved", Get: func(d moved) any { return d.moved }},
	{Name: "worktree", Get: func(d moved) any { return d.worktree }},
}

func (d moved) String() string {
	if d.moved == 0 {
		return fmt.Sprintf("already at the %s of the stack, on %s", d.end, d.branch)
	}
	way, n := "up", d.moved
	if n < 0 {
		way, n = "down", -n
	}
	s := fmt.Sprintf("switched to %s, %d %s", d.branch, n, way)
	if d.skipped > 0 {
		s += fmt.Sprintf(", past %d merged", d.skipped)
	}
	return s
}

func (a *app) moveInStack(ctx context.Context, delta int, printPath bool) (moved, error) {
	store, err := openStacks(ctx)
	if err != nil {
		return moved{}, err
	}
	f, err := store.Read()
	if err != nil {
		return moved{}, err
	}
	current, err := currentStackBranch(ctx)
	if err != nil {
		return moved{}, err
	}
	s, err := stackOf(f, current)
	if err != nil {
		return moved{}, err
	}
	from, to := s.Index(current), stackStep(s, s.Index(current), delta)
	done := moved{branch: current, end: "top"}
	if delta < 0 {
		done.end = "bottom"
	}
	if to != from {
		done.branch, done.moved = s.Branches[to].Name, to-from
		for i := min(from, to) + 1; i < max(from, to); i++ {
			if s.Branches[i].Merged {
				done.skipped++
			}
		}
	} else if a.dryRun {
		a.idle = fmt.Sprintf("already at the %s of the stack", done.end)
	}
	dir, elsewhere, err := a.moveTo(ctx, done.branch)
	if err == nil && elsewhere && !printPath {
		err = checkedOutElsewhere(done.branch, dir)
	}
	done.worktree = dir
	return done, err
}

// stackStep is the position delta branches up from position i of s, or down
// when delta is negative, up to the top or bottom, as gh stack goes: past the
// merged branches, unless it starts on one. The trunk is position -1.
func stackStep(s *stack.Stack, i, delta int) int {
	steps := s.Active()
	if len(steps) == 0 || i >= 0 && s.Branches[i].Merged {
		steps = make([]int, len(s.Branches))
		for j := range steps {
			steps[j] = j
		}
	}
	at := slices.Index(steps, i)
	if i < 0 {
		if delta < 0 {
			return i
		}
		at = -1
	}
	return steps[max(0, min(len(steps)-1, at+delta))]
}
