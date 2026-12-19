package commands

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kosuke9809/ghm/internal/config"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

type prCreateFlags struct {
	title, body, bodyFile, base, head, milestone, template string
	draft, fill, web                                       bool
	reviewers, labels, assignees                           []string
	closes                                                 []int
}

type warning struct {
	Step  string `json:"step"`
	Error string `json:"error"`
}

// createdPR is what pr create prints: the pull request, whether it existed
// already, how it differs from what was asked (食い違い), and what could not
// be added to it.
type createdPR struct {
	pullRequest
	existing   bool
	mismatches []string
	warnings   []warning
}

var prCreateFields = slices.Concat(fieldsOf(prViewFields, func(c createdPR) pullRequest { return c.pullRequest }),
	[]output.Field[createdPR]{
		{Name: "existing", Get: func(c createdPR) any { return c.existing }},
		{Name: "mismatches", Get: func(c createdPR) any { return c.mismatches }},
		{Name: "warnings", Get: func(c createdPR) any { return c.warnings }},
	})

func newPRCreate(a *app) *cobra.Command {
	var f prCreateFlags
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a pull request, or return the open one for the branch",
		Long: "Create a pull request from the current branch, or from --head, into --base or the default branch.\n\n" +
			"ghm never pushes. The branch must be on the work repository, where git push sends it, " +
			"with every local commit; otherwise ghm exits 2 and says what to push.\n\n" +
			"When an open pull request for the branch exists, return it with existing: true instead of failing. " +
			"Its title, body, base and draft state stay as they are; the ones that differ from the flags are listed " +
			"in mismatches and warned about, and a different --base exits 9. The reviewers, labels, assignees and " +
			"milestone it lacks are added.\n\n" +
			"Without --body, --body-file or --fill, the body is --template, else pr.template from the config, " +
			"else .github/pull_request_template.md. --closes adds \"Closes #N\" lines. --reviewer copilot asks " +
			"Copilot for a review. pr.reviewers and pr.labels from the config are added to the flags. A reviewer, " +
			"label, assignee or milestone that cannot be added is a warning, not a failure.",
		Example: "  ghm pr create --title \"Fix the thing\" --body \"Details\"\n" +
			"  ghm pr create --fill --reviewer copilot --label bug --closes 12\n" +
			"  ghm pr create --head someone:their-branch --base main --title \"Their fix\"\n" +
			"  ghm pr create --fill --dry-run --json\n" +
			"  ghm pr create --json number,url,existing,mismatches,warnings",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, prCreateFields)
	flags := cmd.Flags()
	flags.StringVarP(&f.title, "title", "t", "", "Title for the pull request")
	flags.StringVarP(&f.body, "body", "b", "", "Body for the pull request")
	flags.StringVarP(&f.bodyFile, "body-file", "F", "", "Read body text from `file` (use \"-\" to read from standard input)")
	flags.StringVarP(&f.base, "base", "B", "", "The `branch` into which you want your code merged")
	flags.StringVarP(&f.head, "head", "H", "", "The `branch` that contains commits for your pull request, as OWNER:BRANCH for another repository (default [current branch])")
	flags.BoolVarP(&f.draft, "draft", "d", false, "Mark pull request as a draft")
	flags.BoolVarP(&f.fill, "fill", "f", false, "Use commit info for title and body")
	flags.StringSliceVarP(&f.reviewers, "reviewer", "r", nil, "Request reviews from people or teams by their `handle`, or from copilot")
	flags.StringSliceVarP(&f.labels, "label", "l", nil, "Add labels by `name`")
	flags.StringSliceVarP(&f.assignees, "assignee", "a", nil, "Assign people by their `login`. Use \"@me\" to self-assign.")
	flags.StringVarP(&f.milestone, "milestone", "m", "", "Add the pull request to a milestone by `name`")
	flags.StringVarP(&f.template, "template", "T", "", "Template `file` to use as starting body text")
	flags.IntSliceVar(&f.closes, "closes", nil, "Add a \"Closes #`N`\" line to the body for each issue")
	flags.BoolVarP(&f.web, "web", "w", false, "Open the web browser to create a pull request")
	_ = flags.SetAnnotation("web", categoryKey, []string{categoryRead})
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		pr, err := a.createPR(cmd.Context(), &f, cmd.Flags())
		if err != nil || pr == nil {
			return err
		}
		for _, w := range pr.warnings {
			fmt.Fprintf(a.io.Err, "warning: could not add %s: %s\n", w.Step, w.Error)
		}
		if a.dryRun {
			return nil
		}
		if out.JSON() {
			return out.Print(a.io, *pr)
		}
		fmt.Fprintln(a.io.Out, pr.URL)
		return nil
	}
	return cmd
}

// head is the branch a pull request takes its commits from, on the work
// repository (作業リポジトリ).
type head struct {
	repo   repo.Repo
	branch string
	// remote is the git remote for repo, and username the account in its URL.
	remote, username string
	// local is the local branch whose commits must all be on branch. It is
	// empty when --head names the branch.
	local string
}

// label is how the GitHub API names h for a pull request into base.
func (h head) label(base repo.Repo) string {
	if strings.EqualFold(h.repo.String(), base.String()) {
		return h.branch
	}
	return h.repo.Owner + ":" + h.branch
}

// prCreation is one run of pr create, once it knows where the pull request
// goes.
type prCreation struct {
	*app
	f       *prCreateFlags
	flags   *pflag.FlagSet
	cfg     config.Config
	root    string
	remotes []repo.Remote
	base    repo.Repo
	head    head
	c       *github.Client
}

// createPR returns the pull request it created or found, or with --dry-run
// only the warnings. It returns nil for --web.
func (a *app) createPR(ctx context.Context, f *prCreateFlags, flags *pflag.FlagSet) (*createdPR, error) {
	if i := slices.IndexFunc(f.closes, func(n int) bool { return n < 1 }); i >= 0 {
		return nil, output.UsageError(fmt.Sprintf("invalid --closes %d", f.closes[i]), "use an issue number")
	}
	p := &prCreation{app: a, f: f, flags: flags}
	var err error
	p.root, _ = repo.Root(ctx)
	if p.cfg, err = config.Load(p.root); err != nil {
		return nil, err
	}
	if p.base, err = repo.Base(ctx, a.repo); err != nil {
		return nil, err
	}
	p.remotes, _ = repo.Remotes(ctx)
	if p.head, err = resolveHead(ctx, p.base, p.remotes, f.head); err != nil {
		return nil, err
	}
	if p.c, err = a.clientAs(ctx, p.head.username); err != nil {
		return nil, err
	}
	if err := checkPushed(ctx, p.c, p.head); err != nil {
		return nil, err
	}
	wanted, err := wantedExtras(ctx, p.c, f, p.cfg)
	if err != nil {
		return nil, err
	}
	if f.web {
		return nil, p.openWeb(ctx, wanted)
	}

	a.log.Repo = p.base.String()
	existing, _, err := p.c.PullRequests.List(ctx, p.base.Owner, p.base.Name,
		&github.PullRequestListOptions{State: "open", Head: p.head.repo.Owner + ":" + p.head.branch})
	if err != nil {
		return nil, err
	}
	pr := &createdPR{mismatches: []string{}}
	var number int
	if len(existing) > 0 {
		pr.existing = true
		number, pr.mismatches, wanted, err = p.reuse(ctx, existing[0], wanted)
	} else {
		number, err = p.open(ctx)
	}
	if err != nil {
		return nil, err
	}
	pr.warnings = p.addExtras(ctx, number, wanted)
	if a.dryRun {
		return pr, nil
	}
	var data struct {
		Repository struct{ PullRequest pullRequest }
	}
	vars := map[string]any{"owner": p.base.Owner, "repo": p.base.Name, "number": number}
	if err := ghclient.GraphQL(ctx, p.c, prViewQuery, vars, &data); err != nil {
		return nil, err
	}
	pr.pullRequest = data.Repository.PullRequest
	return pr, nil
}

func (p *prCreation) openWeb(ctx context.Context, wanted extras) error {
	baseBranch, err := baseBranch(ctx, p.c, p.base, p.f.base)
	if err != nil {
		return err
	}
	title, body, err := p.compose(ctx, baseBranch)
	if err != nil {
		return err
	}
	return p.browse(ctx, compareURL(p.base, baseBranch, p.head.label(p.base), title, body, wanted, p.f.milestone))
}

// reuse takes old, the open pull request for the head, in place of a new
// one, and returns what of wanted it lacks.
func (p *prCreation) reuse(ctx context.Context, old *github.PullRequest, wanted extras) (number int, differ []string, missing extras, err error) {
	number = old.GetNumber()
	p.log.Target, p.log.Result.URL = "#"+strconv.Itoa(number), old.GetHTMLURL()
	title, body, err := p.compose(ctx, cmp.Or(p.f.base, old.GetBase().GetRef()))
	if err != nil {
		return 0, nil, extras{}, err
	}
	differ = mismatches(p.f, p.flags, old, title, body)
	label := p.head.label(p.base)
	if slices.Contains(differ, "base") {
		return 0, nil, extras{}, &output.Error{Code: output.Unmet, Kind: "base_mismatch",
			Message: fmt.Sprintf("pull request #%d for %s already exists with base %q, not %q", number, label, old.GetBase().GetRef(), p.f.base),
			Hint:    "use that pull request, or change its base on GitHub",
			Extra:   map[string]any{"number": number, "url": old.GetHTMLURL(), "base": old.GetBase().GetRef()}}
	}
	fmt.Fprintf(p.io.Err, "pull request #%d for %s already exists: %s\n", number, label, old.GetHTMLURL())
	if len(differ) > 0 {
		fmt.Fprintf(p.io.Err, "warning: it differs in %s, which ghm leaves as they are\n", strings.Join(differ, ", "))
	}
	missing, err = missingExtras(ctx, p.c, p.base, old, wanted, p.cfg)
	return number, differ, missing, err
}

// open creates the pull request and returns its number, which is 0 under
// --dry-run.
func (p *prCreation) open(ctx context.Context) (int, error) {
	baseBranch, err := baseBranch(ctx, p.c, p.base, p.f.base)
	if err != nil {
		return 0, err
	}
	title, body, err := p.compose(ctx, baseBranch)
	if err != nil {
		return 0, err
	}
	if title == "" && !p.flags.Changed("title") {
		if title, err = p.askTitle(); err != nil {
			return 0, err
		}
	}
	if title == "" {
		return 0, output.UsageError("the title is empty", "pass --title")
	}
	label := p.head.label(p.base)
	create := map[string]any{"title": title, "head": label, "base": baseBranch, "body": body, "draft": p.f.draft}
	if label != p.head.branch {
		create["maintainer_can_modify"] = true
	}
	var created struct {
		Number  int
		HTMLURL string `json:"html_url"`
	}
	if _, err := p.send(ctx, p.c, request{Method: http.MethodPost, Path: "repos/" + p.base.String() + "/pulls", Body: create}, &created); err != nil {
		return 0, err
	}
	p.log.Target, p.log.Result.URL = "#"+strconv.Itoa(created.Number), created.HTMLURL
	return created.Number, nil
}

// resolveHead finds the branch the pull request is from: --head, as BRANCH
// on base or OWNER:BRANCH, or else where git push sends the current branch.
func resolveHead(ctx context.Context, base repo.Repo, remotes []repo.Remote, flag string) (head, error) {
	if flag != "" {
		owner, branch, fork := strings.Cut(flag, ":")
		if !fork {
			return head{repo: base, branch: flag, username: account(ctx, base)}, nil
		}
		h := head{repo: repo.Repo{Host: base.Host, Owner: owner, Name: base.Name}, branch: branch, username: account(ctx, base)}
		for _, r := range repo.GitHubRemotes(remotes) {
			if strings.EqualFold(r.Owner, owner) {
				h.repo.Name, h.remote, h.username = r.Repo, r.Name, r.Username
				break
			}
		}
		return h, nil
	}
	branch, err := repo.CurrentBranch(ctx)
	if errors.Is(err, repo.ErrDetachedHead) {
		return head{}, &output.Error{Code: output.Usage, Kind: "detached_head", Message: err.Error(),
			Hint: "check out a branch, or pass --head"}
	}
	if err != nil {
		return head{}, err
	}
	remote, name, err := repo.PushTarget(ctx, branch)
	if err != nil {
		return head{}, err
	}
	if remote == "" {
		return head{}, notPushed(head{remote: baseRemote(remotes, base), branch: branch, local: branch},
			fmt.Sprintf("branch %q has no upstream, so ghm cannot tell where it is pushed", branch))
	}
	i := slices.IndexFunc(remotes, func(r repo.Remote) bool { return r.Name == remote })
	if i < 0 || remotes[i].Host != base.Host {
		return head{}, output.UsageError(fmt.Sprintf("branch %q is pushed to remote %q, which is not a github.com repository", branch, remote),
			"set its upstream to a github.com remote with `git push -u <remote> "+branch+"`, or pass --head")
	}
	r := remotes[i]
	return head{repo: repo.Repo{Host: r.Host, Owner: r.Owner, Name: r.Repo}, branch: name, remote: r.Name, username: r.Username, local: branch}, nil
}

// baseRemote is the name of the remote for base, or origin when none is.
func baseRemote(remotes []repo.Remote, base repo.Repo) string {
	for _, r := range repo.GitHubRemotes(remotes) {
		if strings.EqualFold(r.Owner+"/"+r.Repo, base.String()) {
			return r.Name
		}
	}
	return "origin"
}

func notPushed(h head, message string) error {
	hint := fmt.Sprintf("push %s to %s first", h.branch, h.repo)
	if h.remote != "" {
		refspec := h.branch
		if h.local != "" && h.local != h.branch {
			refspec = h.local + ":" + h.branch
		}
		hint = fmt.Sprintf("run `git push -u %s %s` first", h.remote, refspec)
	}
	return &output.Error{Code: output.Usage, Kind: "not_pushed", Message: message, Hint: hint,
		Extra: map[string]any{"remote": h.remote, "branch": h.branch}}
}

// checkPushed asks GitHub, not the remote-tracking refs, which can be stale,
// whether h is on the work repository with every commit of its local branch.
func checkPushed(ctx context.Context, c *github.Client, h head) error {
	req, err := c.NewRequest(ctx, http.MethodGet, "repos/"+h.repo.String()+"/branches/"+url.PathEscape(h.branch), nil)
	if err != nil {
		return err
	}
	var b github.Branch
	_, err = c.Do(req, &b)
	if isStatus(err, http.StatusNotFound) {
		return notPushed(h, fmt.Sprintf("branch %q is not on %s", h.branch, h.repo))
	}
	if err != nil || h.local == "" {
		return err
	}
	local, err := repo.Rev(ctx, "refs/heads/"+h.local)
	if err != nil {
		return err
	}
	if remote := b.GetCommit().GetSHA(); local != remote && !repo.IsAncestor(ctx, local, remote) {
		return notPushed(h, fmt.Sprintf("branch %q on %s lacks commits of your local branch %q", h.branch, h.repo, h.local))
	}
	return nil
}

func isStatus(err error, status int) bool {
	resp, ok := errors.AsType[*github.ErrorResponse](err)
	return ok && resp.Response != nil && resp.Response.StatusCode == status
}

// baseBranch is flag, or else the default branch of base.
func baseBranch(ctx context.Context, c *github.Client, base repo.Repo, flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	r, _, err := c.Repositories.Get(ctx, base.Owner, base.Name)
	return r.GetDefaultBranch(), err
}

// compose returns the title and body that the flags, --fill's commits since
// baseBranch, the template and --closes make.
func (p *prCreation) compose(ctx context.Context, baseBranch string) (title, body string, err error) {
	f, flags := p.f, p.flags
	if f.fill {
		if title, body, err = fill(ctx, baseRemote(p.remotes, p.base)+"/"+baseBranch, cmp.Or(p.head.local, p.head.branch)); err != nil {
			return "", "", err
		}
	}
	if flags.Changed("title") {
		title = f.title
	}
	if flags.Changed("body") {
		body = f.body
	}
	if flags.Changed("body-file") {
		if body, err = p.readFile(f.bodyFile); err != nil {
			return "", "", err
		}
	}
	if body == "" {
		if body, err = template(p.root, f.template, p.cfg.PR.Template); err != nil {
			return "", "", err
		}
	}
	if len(f.closes) > 0 {
		lines := make([]string, len(f.closes))
		for i, n := range f.closes {
			lines[i] = "Closes #" + strconv.Itoa(n)
		}
		if body = strings.TrimRight(body, "\n"); body != "" {
			body += "\n\n"
		}
		body += strings.Join(lines, "\n")
	}
	return title, body, nil
}

// fill is gh's --fill: one commit gives the title and body; several give the
// branch name as the title and a list of their subjects as the body.
func fill(ctx context.Context, baseRef, headRef string) (title, body string, err error) {
	commits, err := repo.Commits(ctx, baseRef, headRef)
	if err != nil {
		return "", "", output.UsageError("--fill cannot list the commits since "+baseRef+": "+err.Error(),
			"fetch the base branch, for example with `git fetch`")
	}
	if len(commits) == 1 {
		return commits[0].Title, commits[0].Body, nil
	}
	var b strings.Builder
	for _, commit := range slices.Backward(commits) {
		fmt.Fprintf(&b, "- **%s**\n", commit.Title)
	}
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' {
			return ' '
		}
		return r
	}, headRef), b.String(), nil
}

// template reads the body template: explicit, else configured, both relative
// to root or found in .github/PULL_REQUEST_TEMPLATE/, else
// .github/pull_request_template.md when there is one.
func template(root, explicit, configured string) (string, error) {
	name := cmp.Or(explicit, configured)
	if name == "" {
		data, err := os.ReadFile(filepath.Join(root, ".github", "pull_request_template.md"))
		if err != nil {
			return "", nil
		}
		return string(data), nil
	}
	for _, path := range []string{filepath.Join(root, name), filepath.Join(root, ".github", "PULL_REQUEST_TEMPLATE", name)} {
		if filepath.IsAbs(name) {
			path = name
		}
		if data, err := os.ReadFile(path); err == nil {
			return string(data), nil
		}
	}
	return "", output.UsageError(fmt.Sprintf("cannot read the template %q", name),
		"give a path from the top of the repository, or a file name in .github/PULL_REQUEST_TEMPLATE/")
}

func (a *app) readFile(path string) (string, error) {
	if path == "-" {
		data, err := io.ReadAll(a.io.In)
		return string(data), err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", output.UsageError(err.Error(), "")
	}
	return string(data), nil
}

func (a *app) askTitle() (string, error) {
	if !a.io.Interactive {
		return "", output.UsageError("--title is required when stdin is not a terminal", "pass --title, or --fill to use the commits")
	}
	fmt.Fprint(a.io.Err, "Title: ")
	line, _ := bufio.NewReader(a.io.In).ReadString('\n')
	return strings.TrimSpace(line), nil
}

// mismatches lists the fields of old that differ from those the flags ask
// for. A field the flags leave alone never differs.
func mismatches(f *prCreateFlags, flags *pflag.FlagSet, old *github.PullRequest, title, body string) []string {
	normal := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	differ := []string{}
	if (flags.Changed("title") || f.fill) && title != old.GetTitle() {
		differ = append(differ, "title")
	}
	bodyAsked := f.fill || len(f.closes) > 0 || slices.ContainsFunc([]string{"body", "body-file", "template"}, flags.Changed)
	if bodyAsked && normal(body) != normal(old.GetBody()) {
		differ = append(differ, "body")
	}
	if flags.Changed("base") && f.base != old.GetBase().GetRef() {
		differ = append(differ, "base")
	}
	if flags.Changed("draft") && f.draft != old.GetDraft() {
		differ = append(differ, "draft")
	}
	return differ
}

// extras are what pr create adds to a pull request once it exists.
type extras struct {
	users, teams, labels, assignees []string
	copilot                         bool
	milestone                       string
}

// wantedExtras are the flags' reviewers, labels, assignees and milestone,
// with the config's reviewers and labels, and @me as the viewer's login.
func wantedExtras(ctx context.Context, c *github.Client, f *prCreateFlags, cfg config.Config) (extras, error) {
	x := extras{labels: union(cfg.PR.Labels, f.labels), milestone: f.milestone}
	for _, r := range union(cfg.PR.Reviewers, f.reviewers) {
		switch _, team, isTeam := strings.Cut(r, "/"); {
		case strings.EqualFold(r, "copilot"):
			x.copilot = true
		case isTeam:
			x.teams = append(x.teams, team)
		default:
			x.users = append(x.users, r)
		}
	}
	for _, login := range f.assignees {
		if login == "@me" {
			me, _, err := c.Users.Get(ctx, "")
			if err != nil {
				return extras{}, err
			}
			login = me.GetLogin()
		}
		x.assignees = union(x.assignees, []string{login})
	}
	return x, nil
}

// missingExtras is what of wanted old lacks. Someone who has reviewed it
// counts as a reviewer, so that running pr create again asks no one twice.
func missingExtras(ctx context.Context, c *github.Client, base repo.Repo, old *github.PullRequest, wanted extras, cfg config.Config) (extras, error) {
	var reviewers []string
	for _, u := range old.RequestedReviewers {
		reviewers = append(reviewers, u.GetLogin())
	}
	if len(wanted.users) > 0 || wanted.copilot {
		reviews, _, err := c.PullRequests.ListReviews(ctx, base.Owner, base.Name, old.GetNumber(), &github.ListOptions{PerPage: 100})
		if err != nil {
			return extras{}, err
		}
		for _, r := range reviews {
			reviewers = append(reviewers, r.GetUser().GetLogin())
		}
	}
	var teams, labels, assignees []string
	for _, t := range old.RequestedTeams {
		teams = append(teams, t.GetSlug())
	}
	for _, l := range old.Labels {
		labels = append(labels, l.GetName())
	}
	for _, u := range old.Assignees {
		assignees = append(assignees, u.GetLogin())
	}
	copilots := append([]string{"Copilot", "copilot-pull-request-reviewer", "copilot-pull-request-reviewer[bot]"}, cfg.ReviewBots["copilot"]...)
	missing := extras{
		users:     without(wanted.users, reviewers),
		teams:     without(wanted.teams, teams),
		labels:    without(wanted.labels, labels),
		assignees: without(wanted.assignees, assignees),
		copilot:   wanted.copilot && len(without(copilots, reviewers)) == len(copilots),
	}
	if !strings.EqualFold(old.GetMilestone().GetTitle(), wanted.milestone) {
		missing.milestone = wanted.milestone
	}
	return missing, nil
}

// addExtras adds x to pull request number, which is 0 when --dry-run kept
// it from being created. What fails becomes a warning.
func (p *prCreation) addExtras(ctx context.Context, number int, x extras) []warning {
	c, base := p.c, p.base
	num := "{number}"
	if number > 0 {
		num = strconv.Itoa(number)
	}
	pull, issue := "repos/"+base.String()+"/pulls/"+num, "repos/"+base.String()+"/issues/"+num
	warnings := []warning{}
	try := func(step string, r request, ok func(error) bool) {
		if _, err := p.send(ctx, c, r, nil); err != nil && !ok(err) {
			warnings = append(warnings, warning{step, err.Error()})
		}
	}
	never := func(error) bool { return false }
	if len(x.users) > 0 || len(x.teams) > 0 {
		body := map[string]any{}
		if len(x.users) > 0 {
			body["reviewers"] = x.users
		}
		if len(x.teams) > 0 {
			body["team_reviewers"] = x.teams
		}
		try("reviewer", request{Method: http.MethodPost, Path: pull + "/requested_reviewers", Body: body}, never)
	}
	if x.copilot {
		alreadyPending := func(err error) bool { return isStatus(err, http.StatusConflict) }
		try("reviewer", request{Method: http.MethodPost, Path: pull + "/copilot-code-review",
			Header: http.Header{"X-Github-Api-Version": {copilotAPIVersion}}}, alreadyPending)
	}
	if len(x.labels) > 0 {
		try("label", request{Method: http.MethodPost, Path: issue + "/labels", Body: map[string]any{"labels": x.labels}}, never)
	}
	if len(x.assignees) > 0 {
		try("assignee", request{Method: http.MethodPost, Path: issue + "/assignees", Body: map[string]any{"assignees": x.assignees}}, never)
	}
	if x.milestone != "" {
		n, err := milestoneNumber(ctx, c, base, x.milestone)
		if err != nil {
			warnings = append(warnings, warning{"milestone", err.Error()})
		} else {
			try("milestone", request{Method: http.MethodPatch, Path: issue, Body: map[string]any{"milestone": n}}, never)
		}
	}
	return warnings
}

// copilotAPIVersion is the REST API version the Copilot review request is
// documented under.
const copilotAPIVersion = "2026-03-10"

func milestoneNumber(ctx context.Context, c *github.Client, base repo.Repo, title string) (int, error) {
	milestones, _, err := c.Issues.ListMilestones(ctx, base.Owner, base.Name,
		&github.MilestoneListOptions{State: "open", ListOptions: github.ListOptions{PerPage: 100}})
	if err != nil {
		return 0, err
	}
	for _, m := range milestones {
		if strings.EqualFold(m.GetTitle(), title) {
			return m.GetNumber(), nil
		}
	}
	return 0, fmt.Errorf("no open milestone named %q", title)
}

// compareURL is the page that opens a new pull request, with the title, body,
// labels, assignees and milestone filled in, as gh's --web opens.
func compareURL(base repo.Repo, baseBranch, headLabel, title, body string, x extras, milestone string) string {
	q := url.Values{"expand": {"1"}}
	for key, value := range map[string]string{"title": title, "body": body, "labels": strings.Join(x.labels, ","),
		"assignees": strings.Join(x.assignees, ","), "milestone": milestone} {
		if value != "" {
			q.Set(key, value)
		}
	}
	return fmt.Sprintf("https://github.com/%s/compare/%s...%s?%s", base, url.PathEscape(baseBranch), url.PathEscape(headLabel), q.Encode())
}

// union is a followed by what of b it lacks, ignoring case.
func union(a, b []string) []string {
	return append(slices.Clone(a), without(b, a)...)
}

// without is what of a, once each, b lacks, ignoring case.
func without(a, b []string) []string {
	var out []string
	for _, s := range a {
		has := func(t string) bool { return strings.EqualFold(s, t) }
		if !slices.ContainsFunc(b, has) && !slices.ContainsFunc(out, has) {
			out = append(out, s)
		}
	}
	return out
}
