package commands

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/config"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
	"github.com/kosuke9809/ghm/internal/stack"
)

// pushFlags are the flags that stack push and stack submit share with gh
// stack.
type pushFlags struct {
	remote   string
	noAtomic bool
}

func bindPushFlags(cmd *cobra.Command, f *pushFlags) {
	cmd.Flags().StringVar(&f.remote, "remote", "", "Push to this `remote` (default: where git pushes the current branch)")
	cmd.Flags().BoolVar(&f.noAtomic, "no-atomic", false, "Let the other branches update when one cannot")
}

const pushLong = "Push every branch of the stack that is not merged or queued, in one atomic push: all of them or none. " +
	"Each goes with --force-with-lease on the commit that this clone last fetched or pushed there, so a push never drops " +
	"commits that it has not seen. The remote is --remote, else where git pushes the current branch, else that of the base " +
	"repository."

func newStackPush(a *app) *cobra.Command {
	var f pushFlags
	cmd := &cobra.Command{
		Use:   "push",
		Short: "Push the branches of the stack",
		Long: pushLong + " It makes no pull request; `ghm stack submit` does. When git refuses the push, fetch, look at " +
			"what is new on the branches, and run it again.\n\n" +
			"Exits 9 when git refuses the push (kind push_failed).",
		Example:     "  ghm stack push\n  ghm stack push --remote upstream\n  ghm stack push --dry-run",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, stackPushedFields)
	bindPushFlags(cmd, &f)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		done, err := a.publishStack(cmd.Context(), f, nil)
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return nil
		case out.JSON():
			return out.Print(a.io, done)
		}
		done.printPush(a.io.Out)
		return nil
	}
	return cmd
}

type submitFlags struct {
	auto, open bool
}

func newStackSubmit(a *app) *cobra.Command {
	var f pushFlags
	var s submitFlags
	cmd := &cobra.Command{
		Use:   "submit",
		Short: "Push the stack and make its pull requests and GitHub stack",
		Long: pushLong + "\n\n" +
			"Then each branch without an open pull request gets one into the branch below it: a draft unless --open, with the " +
			"title and body of its one commit, else its name, and the repository's template as the body when there is one. " +
			"--open also marks the existing ones ready for review, and --auto changes nothing, since ghm never opens an " +
			"editor. Last, the pull requests make a stack on GitHub, or the new ones go on top of its stack there. What was " +
			"done stays when a step fails, and the same command goes on from there.\n\n" +
			"Exits 9 when GitHub's stack has other pull requests (kind stack_diverged), or git refuses the push (push_failed).",
		Example:     "  ghm stack submit\n  ghm stack submit --open\n  ghm stack submit --dry-run --json",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, stackSubmittedFields)
	bindPushFlags(cmd, &f)
	cmd.Flags().BoolVar(&s.auto, "auto", false, "Title the pull requests without asking, which ghm always does")
	cmd.Flags().BoolVar(&s.open, "open", false, "Make new pull requests ready for review, and mark existing ones ready")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		done, err := a.publishStack(cmd.Context(), f, &s)
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return nil
		case out.JSON():
			return out.Print(a.io, done)
		}
		done.printSubmit(a.io.Out)
		return nil
	}
	return cmd
}

// published is what stack push or submit did.
type published struct {
	remote  string
	pushed  []string
	skipped []string
	// The rest is submit's.
	prs []submittedPR
	// number is the number of the stack on GitHub, 0 when it has none, and
	// change what submit did to it: stackCreated, stackAdded, or "".
	number int
	change string
	base   repo.Repo
}

// submittedPR is the pull request of a branch that submit pushed.
type submittedPR struct {
	Branch  string `json:"branch"`
	Number  int    `json:"number"`
	URL     string `json:"url"`
	Created bool   `json:"created"`
}

func (d published) url() any {
	if d.number == 0 {
		return nil
	}
	return fmt.Sprintf("https://github.com/%s/stack/%d", d.base, d.number)
}

var stackPushedFields = []output.Field[published]{
	{Name: "remote", Get: func(d published) any { return d.remote }},
	{Name: "pushed", Get: func(d published) any { return append([]string{}, d.pushed...) }},
	{Name: "skipped", Get: func(d published) any { return append([]string{}, d.skipped...) }},
}

var stackSubmittedFields = []output.Field[published]{
	{Name: "number", Get: func(d published) any {
		if d.number == 0 {
			return nil
		}
		return d.number
	}},
	{Name: "url", Get: published.url},
	{Name: "pushed", Get: func(d published) any { return append([]string{}, d.pushed...) }},
	{Name: "pull_requests", Get: func(d published) any { return append([]submittedPR{}, d.prs...) }},
}

func (d published) printPush(w io.Writer) {
	if len(d.pushed) == 0 {
		fmt.Fprintln(w, "nothing to push: every branch is merged or queued")
	} else {
		fmt.Fprintf(w, "pushed %s to %s\n", strings.Join(d.pushed, ", "), d.remote)
	}
	if len(d.skipped) > 0 {
		fmt.Fprintf(w, "skipped %s, merged or queued\n", strings.Join(d.skipped, ", "))
	}
}

func (d published) printSubmit(w io.Writer) {
	d.printPush(w)
	for _, pr := range d.prs {
		made := ""
		if pr.Created {
			made = " (new)"
		}
		fmt.Fprintf(w, "#%d %s%s  %s\n", pr.Number, pr.Branch, made, output.OneLine(pr.URL))
	}
	switch {
	case d.number == 0:
		fmt.Fprintln(w, "no stack on GitHub, which needs two pull requests")
	case d.change == stackCreated:
		fmt.Fprintf(w, "made stack #%d  %s\n", d.number, d.url())
	case d.change == stackAdded:
		fmt.Fprintf(w, "added to stack #%d  %s\n", d.number, d.url())
	default:
		fmt.Fprintf(w, "stack #%d is up to date  %s\n", d.number, d.url())
	}
}

// What submit did to the stack on GitHub, when it did anything.
const (
	stackCreated = "created"
	stackAdded   = "added"
)

// publishStack pushes the stack of the current branch, and with submit makes
// its pull requests and its stack on GitHub. Once something is pushed, the
// local stack keeps what GitHub has of it even when a later step fails.
func (a *app) publishStack(ctx context.Context, f pushFlags, submit *submitFlags) (published, error) {
	store, err := openStacks(ctx)
	if err != nil {
		return published{}, err
	}
	current, err := currentStackBranch(ctx)
	if err != nil {
		return published{}, err
	}
	var done published
	var failure error
	err = a.changeStacks(ctx, store, func(file *stack.File) error {
		s, err := stackOf(file, current)
		if err != nil {
			return err
		}
		p := &publication{app: a, s: s, submit: submit}
		if err := p.prepare(ctx, current, f.remote); err != nil {
			return err
		}
		failure = p.run(ctx, !f.noAtomic)
		recordBases(ctx, s)
		done = p.done
		return nil
	})
	if err != nil {
		return done, err
	}
	return done, failure
}

// publication is one run of stack push or submit on the local stack s.
type publication struct {
	*app
	s      *stack.Stack
	submit *submitFlags
	c      *github.Client
	prs    map[string]stackPR
	// active are the positions of the branches to push, and texts the title
	// and body of each new pull request, by branch.
	active []int
	texts  map[string][2]string
	done   published
}

// prepare reads all that the run needs, and refuses before it changes
// anything.
func (p *publication) prepare(ctx context.Context, current, remoteFlag string) error {
	var err error
	if p.done.base, p.prs, err = p.stackPRs(ctx, p.s); err != nil {
		return err
	}
	if p.done.remote, err = p.pushRemote(ctx, current, remoteFlag); err != nil {
		return err
	}
	p.takePRs()
	if p.log.Target = stackName(p.s); p.done.base != (repo.Repo{}) {
		p.log.Repo = p.done.base.String()
	}
	if p.submit == nil {
		return nil
	}
	if p.done.base, p.c, err = p.baseClient(ctx, repo.Repo{}); err != nil {
		return err
	}
	remotes, _ := repo.Remotes(ctx)
	if r, ok := repo.FindRemote(remotes, p.done.remote); !ok || !r.Is(p.done.base) {
		return output.UsageError(fmt.Sprintf("remote %q is not %s, where the pull requests go", p.done.remote, p.done.base),
			"pass --remote with the remote of "+p.done.base.String())
	}
	if p.s.Number == 0 {
		var none []github.PullRequestStackMinimal
		if err := p.stacksAPI().Get(ctx, "repos/"+p.done.base.String()+"/stacks?per_page=1", &none); isStatus(err, http.StatusNotFound) {
			return stacksUnavailable(p.done.base)
		} else if err != nil {
			return err
		}
	}
	return p.composeNew(ctx)
}

func (p *publication) stacksAPI() *ghclient.Conditional {
	api := ghclient.NewConditional(p.c, requestTimeout)
	api.APIVersion = asyncMergeVersion
	return api
}

// takePRs records the pull requests that GitHub has of the branches, and
// which are merged, and picks the branches to push: those neither merged nor
// queued, as gh stack does.
func (p *publication) takePRs() {
	for i := range p.s.Branches {
		b := &p.s.Branches[i]
		pr, ok := p.prs[b.Name]
		if ok && pr.State != "CLOSED" {
			b.PullRequest = pr.Number
		}
		b.Merged = b.Merged || ok && pr.State == "MERGED"
		if b.Merged || ok && pr.State == "OPEN" && pr.IsInMergeQueue {
			p.done.skipped = append(p.done.skipped, b.Name)
			continue
		}
		p.active = append(p.active, i)
		p.done.pushed = append(p.done.pushed, b.Name)
	}
}

// composeNew makes the title and body of each pull request to make, as gh
// stack does: those of the branch's one commit, else its name; and the
// repository's template as the body when there is one.
func (p *publication) composeNew(ctx context.Context) error {
	root, _ := repo.Root(ctx)
	cfg, err := config.Load(root)
	if err != nil {
		return err
	}
	tmpl, err := template(root, "", cfg.PR.Template)
	if err != nil {
		return err
	}
	p.texts = map[string][2]string{}
	for _, i := range p.active {
		name := p.s.Branches[i].Name
		if pr, ok := p.prs[name]; ok && pr.State == "OPEN" {
			continue
		}
		below := p.s.Below(i)
		commits, err := repo.Commits(ctx, "refs/heads/"+below, "refs/heads/"+name)
		if err != nil {
			return err
		}
		var title, body string
		switch len(commits) {
		case 0:
			return &output.Error{Code: output.Unmet, Kind: "no_commits",
				Message: fmt.Sprintf("branch %s has no commits on top of %s, so it can have no pull request", name, below),
				Hint:    "commit on it first, or take it out of the stack"}
		case 1:
			title, body = commits[0].Title, commits[0].Body
		default:
			title = humanize(name)
		}
		if tmpl != "" {
			body = tmpl
		}
		p.texts[name] = [2]string{title, body}
	}
	return nil
}

// run pushes the branches, and for submit makes the pull requests and the
// stack on GitHub. It returns the first step that failed.
func (p *publication) run(ctx context.Context, atomic bool) error {
	if len(p.active) == 0 {
		return nil
	}
	if err := p.push(ctx, atomic); err != nil {
		p.done.pushed = nil
		return err
	}
	if p.submit == nil {
		return nil
	}
	for _, i := range p.active {
		if err := p.ensurePR(ctx, i); err != nil {
			return err
		}
	}
	return p.ensureStack(ctx)
}

// push pushes the active branches to the remote in one git push. Each lease
// is the commit at the remote-tracking ref, or none for a branch that this
// clone never saw there, which must then be missing there too. The option
// pull.stacked is what gh stack sends, and a remote that takes no options
// gets the push without it.
func (p *publication) push(ctx context.Context, atomic bool) error {
	names := p.done.pushed
	args := []string{"push", "--quiet", "--push-option=pull.stacked"}
	if atomic {
		args = append(args, "--atomic")
	}
	for _, name := range names {
		seen, _ := repo.Rev(ctx, "refs/remotes/"+p.done.remote+"/"+name)
		args = append(args, "--force-with-lease=refs/heads/"+name+":"+seen)
	}
	args = append(args, p.done.remote)
	for _, name := range names {
		args = append(args, "refs/heads/"+name+":refs/heads/"+name)
	}
	p.wrote = !p.dryRun
	message, err := p.git(ctx, args...)
	if err != nil && strings.Contains(message, "push options") {
		message, err = p.git(ctx, slices.Delete(args, 2, 3)...)
	}
	if err == nil {
		return nil
	}
	hint := "nothing was pushed; "
	if !atomic {
		hint = "some branches may be pushed; "
	}
	return &output.Error{Code: output.Unmet, Kind: "push_failed", Message: output.OneLine(message),
		Hint: hint + fmt.Sprintf("run `git fetch %s`, look at what is new on the branches, and run this again", p.done.remote)}
}

// ensurePR makes the pull request of the branch at i, or brings its open one
// to its base and, with --open, out of draft.
func (p *publication) ensurePR(ctx context.Context, i int) error {
	b := &p.s.Branches[i]
	below, path := p.s.Below(i), "repos/"+p.done.base.String()+"/pulls"
	pr, ok := p.prs[b.Name]
	if !ok || pr.State != "OPEN" {
		text := p.texts[b.Name]
		var created struct {
			Number  int
			HTMLURL string `json:"html_url"`
		}
		body := map[string]any{"title": text[0], "head": b.Name, "base": below, "body": text[1], "draft": !p.submit.open}
		if _, err := p.send(ctx, p.c, request{Method: http.MethodPost, Path: path, Body: body}, &created); err != nil {
			return err
		}
		b.PullRequest = created.Number
		p.done.prs = append(p.done.prs, submittedPR{Branch: b.Name, Number: created.Number, URL: created.HTMLURL, Created: true})
		return nil
	}
	p.done.prs = append(p.done.prs, submittedPR{Branch: b.Name, Number: pr.Number, URL: pr.URL})
	if pr.BaseRefName != below {
		if p.s.Number != 0 {
			fmt.Fprintf(p.io.Err, "warning: pull request #%d is into %s, not %s, and GitHub keeps the bases in its stack #%d\n",
				pr.Number, output.OneLine(pr.BaseRefName), below, p.s.Number)
		} else if _, err := p.send(ctx, p.c, request{Method: http.MethodPatch, Path: path + "/" + strconv.Itoa(pr.Number),
			Body: map[string]any{"base": below}}, nil); err != nil {
			return err
		}
	}
	if p.submit.open && pr.IsDraft {
		var changed struct {
			Changed struct{ PullRequest pullRequest }
		}
		return p.mutate(ctx, p.c, readyMutation, map[string]any{"id": pr.ID}, &changed)
	}
	return nil
}

// ensureStack makes the pull requests a stack on GitHub, or adds the new ones
// on top of the stack that they are in.
func (p *publication) ensureStack(ctx context.Context) error {
	var remote *github.PullRequestStackMinimal
	var err error
	if p.s.Number != 0 {
		if remote, err = getStack(ctx, p.stacksAPI(), p.done.base, p.s.Number); err != nil {
			return err
		}
	}
	if remote == nil {
		want := p.members(nil)
		if len(want) < 2 {
			p.s.Number = 0
			return nil
		}
		var made github.PullRequestStackMinimal
		status := p.log.Result.Status
		_, err := p.sendStack(ctx, "", want, &made)
		if !isStatus(err, http.StatusUnprocessableEntity) {
			p.s.Number, p.done.number, p.done.change = made.Number, made.Number, stackCreated
			return err
		}
		p.log.Result.Status = status // the 422 wrote nothing
		// GitHub refuses pull requests that are in a stack already. That
		// stack is this one when it has the bottom ones in order.
		if remote, _, _ = stackOfPR(ctx, p.stacksAPI(), p.done.base, want[0].(int)); remote == nil {
			return &output.Error{Code: output.Unmet, Kind: "stack_refused", Message: "GitHub refused the stack: " + apiMessage(err)}
		}
	}
	have := make([]int, len(remote.PullRequests))
	for i, pr := range remote.PullRequests {
		have[i] = pr.Number
	}
	want := p.members(have)
	p.s.Number, p.done.number = remote.Number, remote.Number
	if len(want) < len(have) || !slices.EqualFunc(have, want[:len(have)], func(n int, w any) bool { return n == w }) {
		return &output.Error{Code: output.Unmet, Kind: "stack_diverged",
			Message: fmt.Sprintf("stack #%d on GitHub has the pull requests %v, and this stack would have %v", remote.Number, have, want),
			Hint:    "make the local stack match GitHub's, or unstack GitHub's with `ghm stack unstack`",
			Extra:   map[string]any{"number": remote.Number, "remote": have, "local": want}}
	}
	if len(want) > len(have) {
		p.done.change = stackAdded
		_, err = p.sendStack(ctx, fmt.Sprintf("/%d/add", remote.Number), want[len(have):], nil)
	}
	return err
}

// members are the pull requests of the stack's branches, bottom first: those
// not merged, and the merged ones that GitHub's stack has. With --dry-run a
// new one is a string that names its branch.
func (p *publication) members(have []int) []any {
	var want []any
	for _, b := range p.s.Branches {
		switch {
		case b.PullRequest == 0 && p.dryRun && slices.Contains(p.done.pushed, b.Name):
			want = append(want, "<new pull request of "+b.Name+">")
		case b.PullRequest != 0 && (!b.Merged || slices.Contains(have, b.PullRequest)):
			want = append(want, b.PullRequest)
		}
	}
	return want
}

// sendStack sends a write of the stacks API under path, after
// repos/OWNER/REPO/stacks. GitHub answers 409 while another request changes
// the same stack, so it tries again after a short wait.
func (p *publication) sendStack(ctx context.Context, path string, prs []any, v any) (*github.Response, error) {
	r := request{Method: http.MethodPost, Path: "repos/" + p.done.base.String() + "/stacks" + path,
		Body: map[string]any{"pull_requests": prs}, Header: http.Header{"X-Github-Api-Version": {asyncMergeVersion}}}
	return p.retryConflict(ctx, func() (*github.Response, error) { return p.send(ctx, p.c, r, v) })
}

// retryConflict runs send again while GitHub answers 409, up to three times,
// after one, two and four seconds.
func (a *app) retryConflict(ctx context.Context, send func() (*github.Response, error)) (*github.Response, error) {
	for wait := time.Second; ; wait *= 2 {
		status := a.log.Result.Status
		resp, err := send()
		if !isStatus(err, http.StatusConflict) || wait > 4*time.Second {
			return resp, err
		}
		a.log.Result.Status = status // the 409 wrote nothing
		if err := a.cfg.Clock.Sleep(ctx, wait); err != nil {
			return resp, err
		}
	}
}

// pushRemote is where stack push and submit push: flag, else where git pushes
// branch, else the remote of the base repository.
func (a *app) pushRemote(ctx context.Context, branch, flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if remote, _, err := repo.PushTarget(ctx, branch); err != nil || remote != "" {
		return remote, err
	}
	return a.baseRemote(ctx), nil
}

// apiMessage is the message of GitHub's error response, on one line.
func apiMessage(err error) string {
	return output.OneLine(output.Classify(err).Message)
}
