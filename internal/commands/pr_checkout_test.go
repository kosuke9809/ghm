package commands_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// headPR is pull request #7 as GitHub describes it, from a branch of owner's
// repository.
type headPR struct {
	owner, branch                      string
	branchDeleted, forkDeleted, locked bool
}

func (p headPR) node(head string) string {
	headRef, headRepo := `{"name":"x"}`, `{"name":"r"}`
	if p.branchDeleted || p.forkDeleted {
		headRef = "null"
	}
	if p.forkDeleted {
		headRepo = "null"
	}
	fork := p.owner != "o"
	return fmt.Sprintf(`{"number":7,"headRefName":%q,"headRefOid":%q,"headRef":%s,"headRepository":%s,"headRepositoryOwner":{"login":%q},`+
		`"isCrossRepository":%t,"maintainerCanModify":%t}`, p.branch, head, headRef, headRepo, p.owner, fork, fork && !p.locked)
}

// checkoutLab is a clone of github.com/o/r, where main has the commit base
// and pull request #7 the commits first and head on top of it, which the clone
// has not fetched. GitHub is local bare repositories, which git reaches over a stand-in for ssh. origin
// replaces the URL of that remote at the end.
type checkoutLab struct {
	t                 *testing.T
	root              string
	base, first, head string
	api               *fakeGraphQL
}

func newCheckoutLab(t *testing.T, pr headPR, origin ...string) *checkoutLab {
	t.Helper()
	githubRepo(t, []string{"remote", "set-url", "origin", "git@github.com:o/r.git"}, []string{"config", "--global", "user.name", "t"},
		[]string{"config", "--global", "user.email", "t@example.com"}, []string{"config", "ghm.base-repo", "o/r"}, []string{"symbolic-ref", "HEAD", "refs/heads/main"})
	lab := &checkoutLab{t: t, root: gitHubOverSSH(t)}
	seed := filepath.Join(lab.root, "seed")
	gitOut(t, "init", "-q", "-b", "main", seed)
	commit := func(file, content string) string {
		writeFile(t, filepath.Join(seed, file), content)
		gitOut(t, "-C", seed, "add", "-f", ".")
		gitOut(t, "-C", seed, "commit", "-q", "-m", file)
		return gitOut(t, "-C", seed, "rev-parse", "HEAD")
	}
	writeFile(t, filepath.Join(seed, ".gitignore"), ".env\n")
	lab.base = commit("a.txt", "base\n")
	lab.first = commit("a.txt", "first\n")
	lab.head = commit(".env", "from the pull request\n")
	lab.push("o", lab.base, "refs/heads/main")
	gitOut(t, "fetch", "-q", "origin")
	gitOut(t, "reset", "-q", "--hard", lab.base)
	gitOut(t, "branch", "-q", "--set-upstream-to=origin/main")
	lab.push("o", lab.head, "refs/pull/7/head")
	if !pr.branchDeleted && !pr.forkDeleted {
		lab.push(pr.owner, lab.head, "refs/heads/"+pr.branch)
	}
	if len(origin) > 0 {
		gitOut(t, "remote", "set-url", "origin", origin[0])
	}

	lab.api = graphQL(t, func(c gqlCall) string {
		if strings.Contains(c.Query, "pullRequests(headRefName:") {
			return data(fmt.Sprintf(`{"repository":{"pullRequests":{"nodes":[{"number":9,"state":"OPEN","headRepositoryOwner":{"login":"bob"}},`+
				`{"number":7,"state":"OPEN","headRepositoryOwner":{"login":%q}}]}}}`, pr.owner))
		}
		return data(`{"repository":{"defaultBranchRef":{"name":"main"},"pullRequest":` + pr.node(lab.head) + `}}`)
	})
	return lab
}

// gitHubOverSSH makes empty repositories for the owners o, alice and bob, which
// git reaches at git@github.com:OWNER/r.git for the rest of the test, and
// returns the directory they are in.
func gitHubOverSSH(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	ssh := filepath.Join(root, "ssh")
	script := fmt.Sprintf("#!/bin/sh\n{ echo \"$@\"; env; } >> '%s/ssh.log'\nfor last; do :; done\ncd '%[1]s' && eval \"exec git ${last#git-}\"\n", root)
	if err := os.WriteFile(ssh, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", "'"+ssh+"'")
	t.Setenv("GIT_SSH_VARIANT", "ssh")

	for _, owner := range []string{"o", "alice", "bob"} {
		gitOut(t, "init", "-q", "--bare", "-b", "main", filepath.Join(root, owner, "r.git"))
	}
	return root
}

// push puts commit, which the seed repository has, at ref of owner's
// repository.
func (l *checkoutLab) push(owner, commit, ref string) {
	l.t.Helper()
	gitOut(l.t, "-C", filepath.Join(l.root, "seed"), "push", "-q", filepath.Join(l.root, owner, "r.git"), commit+":"+ref)
}

// remoteRef is the commit that ref of owner's repository has, or "".
func (l *checkoutLab) remoteRef(owner, ref string) string {
	out, _ := exec.Command("git", "-C", filepath.Join(l.root, owner, "r.git"), "rev-parse", "--verify", "-q", ref).Output()
	return strings.TrimSpace(string(out))
}

func (l *checkoutLab) run(args ...string) result {
	l.t.Helper()
	got := run(l.t, opts{api: l.api.Server}, append([]string{"pr", "checkout", "7"}, args...)...)
	assertNoSecret(l.t, got)
	return got
}

// fetchHead brings the pull request's commits into the clone.
func (l *checkoutLab) fetchHead() {
	l.t.Helper()
	gitOut(l.t, "fetch", "-q", "origin", "refs/pull/7/head")
}

// state is all of the user's that a checkout could change: branches, HEAD,
// config, and the files with their status. Remote-tracking refs are not, as
// any git fetch moves them.
func (l *checkoutLab) state() string {
	l.t.Helper()
	s := gitOut(l.t, "for-each-ref", "refs/heads", "refs/tags") + "\n" + gitOut(l.t, "config", "--local", "--list") + "\n" + gitOut(l.t, "status", "--porcelain=v2", "--branch", "--ignored")
	head, err := os.ReadFile(gitOut(l.t, "rev-parse", "--git-path", "HEAD"))
	if err != nil {
		l.t.Fatal(err)
	}
	s += "\n" + string(head) + gitOut(l.t, "diff") + gitOut(l.t, "diff", "--cached")
	for _, f := range []string{"a.txt", ".env"} {
		b, _ := os.ReadFile(f)
		s += "\n" + f + ": " + string(b)
	}
	return s
}

func currentBranchOf(t *testing.T) string {
	t.Helper()
	return gitOut(t, "branch", "--show-current")
}

func TestPRCheckoutFollowsThePullRequest(t *testing.T) {
	const forkURL = "git@github.com:alice/r.git"
	tests := []struct {
		name          string
		pr            headPR
		git           []string
		args          []string
		branch        string
		remote, merge string
		// pushed is whose branch git push updates, "" when git refuses to.
		pushed string
	}{
		{"branch of the base repository", headPR{owner: "o", branch: "feat/x"}, nil, nil,
			"feat/x", "origin", "refs/heads/feat/x", "o"},
		{"fork", headPR{owner: "alice", branch: "feat/x"}, nil, nil,
			"feat/x", forkURL, "refs/heads/feat/x", "alice"},
		{"fork with a remote", headPR{owner: "alice", branch: "feat/x"}, []string{"remote", "add", "al", forkURL}, nil,
			"feat/x", "al", "refs/heads/feat/x", "alice"},
		{"fork that maintainers cannot push to", headPR{owner: "alice", branch: "feat/x", locked: true}, nil, nil,
			"feat/x", "origin", "refs/pull/7/head", ""},
		{"deleted fork", headPR{owner: "alice", branch: "feat/x", forkDeleted: true}, nil, nil,
			"feat/x", "origin", "refs/pull/7/head", ""},
		{"deleted branch", headPR{owner: "o", branch: "feat/x", branchDeleted: true}, nil, nil,
			"feat/x", "origin", "refs/pull/7/head", ""},
		{"fork's default branch", headPR{owner: "alice", branch: "main"}, nil, nil,
			"alice/main", forkURL, "refs/heads/main", ""},
		{"--branch", headPR{owner: "o", branch: "feat/x"}, nil, []string{"--branch", "mine"},
			"mine", "origin", "refs/heads/feat/x", ""},
		{"push goes elsewhere by default", headPR{owner: "o", branch: "feat/x"}, []string{"config", "remote.pushDefault", forkURL}, nil,
			"feat/x", "origin", "refs/heads/feat/x", "o"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lab := newCheckoutLab(t, tt.pr)
			if tt.git != nil {
				gitOut(t, tt.git...)
			}

			got := lab.run(append(tt.args, "--json")...)

			if got.code != output.OK {
				t.Fatalf("got %d %s", got.code, got.stderr)
			}
			want := map[string]any{"number": 7.0, "headRefName": tt.pr.branch, "headRefOid": lab.head, "branch": tt.branch, "action": "created", "previousOid": ""}
			if obj := decode[map[string]any](t, got.stdout); !reflect.DeepEqual(obj, want) {
				t.Errorf("got %v, want %v", obj, want)
			}
			if b, head := currentBranchOf(t), gitOut(t, "rev-parse", "HEAD"); b != tt.branch || head != lab.head {
				t.Errorf("on %s at %s, want %s at %s", b, head, tt.branch, lab.head)
			}
			if remote, merge := gitOut(t, "config", "branch."+tt.branch+".remote"), gitOut(t, "config", "branch."+tt.branch+".merge"); remote != tt.remote || merge != tt.merge {
				t.Errorf("follows %s %s, want %s %s", remote, merge, tt.remote, tt.merge)
			}

			if n := lab.viewed(); n != 7.0 {
				t.Errorf("pr view found #%v, want #7", n)
			}

			gitOut(t, "commit", "-q", "--allow-empty", "-m", "mine")
			mine := gitOut(t, "rev-parse", "HEAD")
			out, err := exec.Command("git", "push").CombinedOutput()
			if (err == nil) != (tt.pushed != "") {
				t.Errorf("git push: %v\n%s", err, out)
			}
			if tt.pushed != "" && lab.remoteRef(tt.pushed, "refs/heads/"+tt.pr.branch) != mine {
				t.Errorf("git push did not update %s's %s:\n%s", tt.pushed, tt.pr.branch, out)
			}

			log, err := os.ReadFile(filepath.Join(lab.root, "ssh.log"))
			if err != nil || strings.Contains(string(log), secret) {
				t.Errorf("ghm gave git its credential, or git ran no ssh: %v", err)
			}
		})
	}
}

// viewed is the number of the pull request that pr view asks GitHub for on
// the current branch.
func (l *checkoutLab) viewed() any {
	l.t.Helper()
	got := run(l.t, opts{api: l.api.Server}, "pr", "view", "--json", "number")
	if got.code != output.OK {
		l.t.Fatalf("pr view: got %d %s", got.code, got.stderr)
	}
	calls := l.api.Calls()
	return calls[len(calls)-1].Variables["number"]
}

func TestPRCheckoutOfAnExistingBranch(t *testing.T) {
	// Each case starts with feat/x at start, plus a commit of its own when own.
	tests := []struct {
		name   string
		start  func(*checkoutLab) string
		own    bool
		args   []string
		code   output.ExitCode
		action string
	}{
		{"behind", func(l *checkoutLab) string { return l.first }, false, nil, output.OK, "updated"},
		{"behind with --force", func(l *checkoutLab) string { return l.first }, false, []string{"--force"}, output.OK, "updated"},
		{"level", func(l *checkoutLab) string { return l.head }, false, nil, output.OK, "unchanged"},
		{"ahead", func(l *checkoutLab) string { return l.head }, true, nil, output.OK, "ahead"},
		{"ahead with --force", func(l *checkoutLab) string { return l.head }, true, []string{"--force"}, output.OK, "reset"},
		{"diverged", func(l *checkoutLab) string { return l.first }, true, nil, output.Unmet, ""},
		{"diverged with --force", func(l *checkoutLab) string { return l.first }, true, []string{"--force"}, output.OK, "reset"},
	}
	for _, tt := range tests {
		for _, current := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, current %t", tt.name, current), func(t *testing.T) {
				lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
				lab.fetchHead()
				gitOut(t, "switch", "-q", "--no-track", "-c", "feat/x", tt.start(lab))
				if tt.own {
					gitOut(t, "commit", "-q", "--allow-empty", "-m", "mine")
				}
				local := gitOut(t, "rev-parse", "feat/x")
				if !current {
					gitOut(t, "switch", "-q", "main")
				}
				before := lab.state()

				got := lab.run(append(tt.args, "--json")...)

				if got.code != tt.code {
					t.Fatalf("got %d %s", got.code, got.stderr)
				}
				if tt.code != output.OK {
					if e := jsonError(t, got.stderr); e["kind"] != "diverged" || e["localOid"] != local || !strings.Contains(e["hint"].(string), "--force") {
						t.Errorf("error = %v", e)
					}
					if after := lab.state(); after != before {
						t.Errorf("changed\n%s\nto\n%s", before, after)
					}
					return
				}
				wantAt, wantPrevious := lab.head, ""
				switch tt.action {
				case "ahead":
					wantAt = local
				case "updated", "reset":
					wantPrevious = local
				}
				obj := decode[map[string]any](t, got.stdout)
				if obj["action"] != tt.action || obj["previousOid"] != wantPrevious || obj["headRefOid"] != lab.head {
					t.Errorf("got %v, want action %s from %q", obj, tt.action, wantPrevious)
				}
				if b, at := currentBranchOf(t), gitOut(t, "rev-parse", "HEAD"); b != "feat/x" || at != wantAt {
					t.Errorf("on %s at %s, want feat/x at %s", b, at, wantAt)
				}
				if merge := gitOut(t, "config", "branch.feat/x.merge"); merge != "refs/heads/feat/x" {
					t.Errorf("follows %s", merge)
				}

				again := lab.run("--json")

				if a := decode[map[string]any](t, again.stdout)["action"]; again.code != output.OK || (a != "unchanged" && a != "ahead") {
					t.Errorf("a second run: got %d %v", again.code, a)
				}
			})
		}
	}
}

func TestPRCheckoutForceSaysHowToGetTheCommitsBack(t *testing.T) {
	lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
	gitOut(t, "switch", "-q", "-c", "feat/x")
	gitOut(t, "commit", "-q", "--allow-empty", "-m", "mine")
	mine := gitOut(t, "rev-parse", "HEAD")

	got := lab.run("--force")

	if got.code != output.OK || !strings.Contains(got.stdout, "`git branch <name> "+mine+"`") {
		t.Errorf("got %d %q, want the command for %s", got.code, got.stdout, mine)
	}
}

func TestPRCheckoutNeverOverwritesUncommittedWork(t *testing.T) {
	write := func(file, content string) func(*testing.T) {
		return func(t *testing.T) { writeFile(t, file, content) }
	}
	works := map[string]func(*testing.T){
		"changed file":  write("a.txt", "mine\n"),
		"ignored file":  write(".env", "SECRET=1\n"),
		"staged change": func(t *testing.T) { writeFile(t, "a.txt", "mine\n"); gitOut(t, "add", "a.txt") },
		"staged and changed again": func(t *testing.T) {
			writeFile(t, "a.txt", "staged\n")
			gitOut(t, "add", "a.txt")
			writeFile(t, "a.txt", "mine\n")
		},
		"merge in progress": func(t *testing.T) {
			gitOut(t, "branch", "other")
			gitOut(t, commitArgs("ours")...)
			gitOut(t, "switch", "-q", "other")
			gitOut(t, commitArgs("theirs")...)
			gitOut(t, "switch", "-q", "-")
			gitOut(t, "merge", "-q", "--no-commit", "--no-ff", "other")
		},
	}
	// feat/x is missing, there but not current, or current.
	checkouts := []struct{ feat, flag string }{{"missing", "--json"}, {"other", "--force"}, {"current", "--force"}, {"current", "--detach"}}
	for name, work := range works {
		for _, c := range checkouts {
			t.Run(fmt.Sprintf("%s, feat %s, %s", name, c.feat, c.flag), func(t *testing.T) {
				lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
				switch c.feat {
				case "other":
					gitOut(t, "branch", "--no-track", "feat/x")
				case "current":
					gitOut(t, "switch", "-q", "--no-track", "-c", "feat/x")
				}
				work(t)
				before := lab.state()

				got := lab.run(c.flag, "--json")

				if got.code != output.Unmet {
					t.Fatalf("got %d %s%s", got.code, got.stdout, got.stderr)
				}
				if e := jsonError(t, got.stderr); e["kind"] != "checkout_refused" || e["hint"] == "" {
					t.Errorf("error = %v", e)
				}
				if after := lab.state(); after != before {
					t.Errorf("changed\n%s\nto\n%s", before, after)
				}
			})
		}
	}
}

func TestPRCheckoutKeepsUncommittedWorkThatIsNotInTheWay(t *testing.T) {
	lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
	writeFile(t, ".gitignore", ".env\nmine\n")
	writeFile(t, "new.txt", "mine\n")
	gitOut(t, "add", "new.txt")

	got := lab.run()

	if got.code != output.OK || currentBranchOf(t) != "feat/x" {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	if s := gitOut(t, "status", "--porcelain"); s != "M .gitignore\nA  new.txt" {
		t.Errorf("status = %q", s)
	}
}

func TestPRCheckoutStopsAtABranchOfAnotherWorktree(t *testing.T) {
	for _, args := range [][]string{nil, {"--force"}, {"--dry-run"}} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
			dir := filepath.Join(lab.root, "other worktree")
			gitOut(t, "worktree", "add", "-q", "--no-track", "-b", "feat/x", dir)
			before := lab.state()

			got := lab.run(append(args, "--json")...)

			e := jsonError(t, got.stderr)
			if got.code != output.Unmet || e["kind"] != "checked_out_elsewhere" || e["worktree"] != gitOut(t, "-C", dir, "rev-parse", "--show-toplevel") {
				t.Errorf("got %d %v, want 9 and %s", got.code, e, dir)
			}
			if after := lab.state(); after != before {
				t.Errorf("changed\n%s\nto\n%s", before, after)
			}
			if other := lab.run("--branch", "mine"); other.code != output.OK || currentBranchOf(t) != "mine" {
				t.Errorf("--branch: got %d %s", other.code, other.stderr)
			}
		})
	}
}

func TestPRCheckoutLeavesABranchThatFollowsAnotherOne(t *testing.T) {
	tests := []struct {
		name          string
		config        [][]string
		follows, flag string
	}{
		// A local develop that is behind must not take in a fork's develop.
		{"same name in the base repository", [][]string{{"remote", "origin"}, {"merge", "refs/heads/patch"}}, "patch of o/r", "--force"},
		{"same name in another fork", [][]string{{"remote", "https://tok@github.com/bob/r"}, {"merge", "refs/heads/patch"}}, "patch of bob/r", "--force"},
		{"another pull request", [][]string{{"remote", "origin"}, {"merge", "refs/pull/5/head"}}, "refs/pull/5/head of o/r", "--force"},
		{"another pull request with its branch", [][]string{{"remote", "origin"}, {"pushRemote", "origin"}, {"merge", "refs/heads/other"}}, "other of o/r", "-f"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lab := newCheckoutLab(t, headPR{owner: "alice", branch: "patch"})
			gitOut(t, "branch", "--no-track", "patch")
			for _, kv := range tt.config {
				gitOut(t, "config", "branch.patch."+kv[0], kv[1])
			}
			before := lab.state()

			got := lab.run("--json")

			if e := jsonError(t, got.stderr); got.code != output.Unmet || e["kind"] != "branch_in_use" || !strings.Contains(e["message"].(string), "follows "+tt.follows+",") {
				t.Errorf("got %d %v", got.code, e)
			}
			if after := lab.state(); after != before {
				t.Errorf("changed\n%s\nto\n%s", before, after)
			}

			forced := lab.run(tt.flag)

			if forced.code != output.OK || !strings.Contains(forced.stderr, "followed "+tt.follows+" until now") || gitOut(t, "rev-parse", "patch") != lab.head {
				t.Errorf("--force: got %d %s%s", forced.code, forced.stdout, forced.stderr)
			}
			if n := lab.viewed(); n != 7.0 {
				t.Errorf("--force: pr view found #%v, want #7", n)
			}
		})
	}
}

func TestPRCheckoutWarnsAboutAnUpstreamItKeeps(t *testing.T) {
	lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
	gitOut(t, "branch", "-q", "--track", "feat/x", "origin/main")

	got := lab.run()

	if got.code != output.OK || !strings.Contains(got.stderr, "still follows main of o/r") || gitOut(t, "config", "branch.feat/x.merge") != "refs/heads/main" {
		t.Errorf("got %d %q, upstream %s", got.code, got.stderr, gitOut(t, "config", "branch.feat/x.merge"))
	}
}

func TestPRCheckoutOfItsOwnDefaultBranchFork(t *testing.T) {
	lab := newCheckoutLab(t, headPR{owner: "alice", branch: "main"})
	gitOut(t, "remote", "add", "al", "git@github.com:alice/r.git")
	gitOut(t, "config", "branch.main.remote", "al")

	got := lab.run()

	if got.code != output.OK || currentBranchOf(t) != "main" || gitOut(t, "rev-parse", "main") != lab.head {
		t.Errorf("got %d %s%s on %s", got.code, got.stdout, got.stderr, currentBranchOf(t))
	}
}

func TestPRCheckoutTakesNoBranchNameForAnOption(t *testing.T) {
	for i, tt := range []struct {
		branch string
		// valid is whether git takes it for a local branch.
		valid bool
	}{
		{"-f", false}, {"--orphan", false}, {"--upload-pack=touch${IFS}pwned", false}, {"HEAD", false},
		{"+x", true}, {"$(touch${IFS}pwned)", true}, {"a;touch${IFS}pwned", true}, {"it's", true}, {"a.txt", true}, {"v1", true}, {"日本語", true},
	} {
		// A test's name is part of the path of its credential helper, which a shell runs.
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Logf("branch %q", tt.branch)
			lab := newCheckoutLab(t, headPR{owner: "o", branch: tt.branch})
			gitOut(t, "tag", "v1", lab.base)
			before := lab.state()

			got := lab.run("--json")

			if !tt.valid {
				if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "invalid_branch_name" || !strings.Contains(e["hint"].(string), "--branch") {
					t.Errorf("got %d %v", got.code, e)
				}
				if after := lab.state(); after != before {
					t.Errorf("changed\n%s\nto\n%s", before, after)
				}
				got = lab.run("--branch", "safe")
			}
			// Again from elsewhere, now that the branch exists.
			gitOut(t, "switch", "-q", "main")
			again := lab.run(map[bool][]string{true: nil, false: {"--branch", "safe"}}[tt.valid]...)

			local := map[bool]string{true: tt.branch, false: "safe"}[tt.valid]
			if got.code != output.OK || again.code != output.OK || currentBranchOf(t) != local || gitOut(t, "rev-parse", "HEAD") != lab.head {
				t.Errorf("got %d %s, then %d %s, on %s", got.code, got.stderr, again.code, again.stderr, currentBranchOf(t))
			}
			if merge := gitOut(t, "config", "branch."+local+".merge"); merge != "refs/heads/"+tt.branch {
				t.Errorf("follows %s", merge)
			}
			if _, err := os.Stat("pwned"); err == nil {
				t.Error("the branch name ran as a command")
			}
		})
	}
}

func TestPRCheckoutRefusesANameThatIsNoBranch(t *testing.T) {
	for i, branch := range []string{"a:refs/heads/main", "a*", "@{-1}", "a b", "a\nb"} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Logf("branch %q", branch)
			lab := newCheckoutLab(t, headPR{owner: "o", branch: branch, branchDeleted: true})
			before := lab.state()

			got := lab.run("--branch", "safe")

			if got.code != output.Unexpected || lab.state() != before {
				t.Errorf("got %d %s", got.code, got.stderr)
			}
		})
	}
}

func TestPRCheckoutDetach(t *testing.T) {
	lab := newCheckoutLab(t, headPR{owner: "alice", branch: "feat/x", forkDeleted: true})
	refs := func() string { return gitOut(t, "for-each-ref", "--format=%(refname) %(objectname)") }
	before := refs()

	got := lab.run("--detach", "--json")

	if obj := decode[map[string]any](t, got.stdout); got.code != output.OK || obj["action"] != "detached" || obj["branch"] != "" || obj["headRefOid"] != lab.head {
		t.Errorf("got %d %v %s", got.code, obj, got.stderr)
	}
	if b, at := currentBranchOf(t), gitOut(t, "rev-parse", "HEAD"); b != "" || at != lab.head {
		t.Errorf("on %q at %s", b, at)
	}
	if after := refs(); after != before {
		t.Errorf("refs = %s, want %s", after, before)
	}

	gitOut(t, "commit", "-q", "--allow-empty", "-m", "on no branch")
	mine := gitOut(t, "rev-parse", "--short", "HEAD")

	if left := lab.run(); left.code != output.OK || !strings.Contains(left.stderr, mine) {
		t.Errorf("got %d %q, want a warning about %s", left.code, left.stderr, mine)
	}
}

func TestPRCheckoutDryRunIsWhatRuns(t *testing.T) {
	for name, pr := range map[string]headPR{
		"branch":        {owner: "o", branch: "feat/x"},
		"fork":          {owner: "alice", branch: "main"},
		"shell in name": {owner: "o", branch: "$(touch${IFS}pwned);it's"},
	} {
		t.Run(name, func(t *testing.T) {
			lab := newCheckoutLab(t, pr)
			before := lab.state()

			plan := lab.run("--dry-run")
			asJSON := lab.run("--dry-run", "--json")

			if plan.code != output.OK || lab.state() != before {
				t.Fatalf("got %d %s, or the dry run changed something", plan.code, plan.stderr)
			}
			if err := exec.Command("git", "cat-file", "-e", lab.head).Run(); err == nil {
				t.Error("the dry run fetched")
			}
			ops := decode[struct{ Operations []struct{ Command []string } }](t, asJSON.stdout).Operations
			if lines := strings.Count(plan.stdout, "\n"); len(ops) != lines || len(ops) < 3 || ops[0].Command[1] != "fetch" {
				t.Errorf("JSON plan %v for\n%s", ops, plan.stdout)
			}

			if out, err := exec.Command("sh", "-ec", plan.stdout).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}

			byHand := lab.state()
			if got := lab.run("--json"); decode[map[string]any](t, got.stdout)["action"] != "unchanged" || lab.state() != byHand {
				t.Errorf("the plan left something to do: %s%s", got.stdout, got.stderr)
			}
			if _, err := os.Stat("pwned"); err == nil {
				t.Error("the branch name ran as a command")
			}
		})
	}
}

func TestPRCheckoutDryRunSaysWhatItCannotTell(t *testing.T) {
	lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
	gitOut(t, "branch", "--no-track", "feat/x")

	got := lab.run("--dry-run")

	if got.code != output.OK || !strings.Contains(got.stderr, "does not fetch") || !strings.Contains(got.stdout, "-C feat/x "+lab.head) {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestPRCheckoutSurvivesAFailingHook(t *testing.T) {
	lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})
	if err := os.WriteFile(filepath.Join(".git", "hooks", "post-checkout"), []byte("#!/bin/sh\necho no lfs >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got := lab.run()

	if got.code != output.OK || !strings.Contains(got.stderr, "no lfs") || gitOut(t, "config", "branch.feat/x.merge") != "refs/heads/feat/x" {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}

func TestPRCheckoutNeverStoresTheTokenOfARemote(t *testing.T) {
	const token = "ghp_0123456789abcdefghijklmnopqrstuvwxyz"
	for url, want := range map[string]string{
		"https://alice:" + token + "@github.com/o/r.git": "https://alice@github.com/bob/r.git",
		"https://" + token + "@github.com/o/r.git":       "https://github.com/bob/r.git",
		"https://github.com/o/r":                         "https://github.com/bob/r.git",
		"ssh://git@ssh.github.com:443/o/r.git":           "ssh://git@ssh.github.com:443/bob/r.git",
	} {
		t.Run(want, func(t *testing.T) {
			lab := newCheckoutLab(t, headPR{owner: "bob", branch: "feat/x"}, url)

			got := lab.run("--dry-run")

			if got.code != output.OK || !strings.Contains(got.stdout, "git config branch.feat/x.remote "+want+"\n") || strings.Contains(got.stdout+got.stderr, token) {
				t.Errorf("got %d\n%s%s", got.code, got.stdout, got.stderr)
			}
		})
	}
}

func TestPRCheckoutUsageErrors(t *testing.T) {
	t.Run("outside a git repository", func(t *testing.T) {
		t.Chdir(t.TempDir())
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(gitDir(t)))

		got := run(t, opts{}, "pr", "checkout", "7", "-R", "o/r", "--json")

		if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "not_git_repository" {
			t.Errorf("got %d %v", got.code, e)
		}
	})
	for name, args := range map[string][]string{
		"no pull request":     {"pr", "checkout"},
		"--branch, --detach":  {"pr", "checkout", "7", "--branch", "x", "--detach"},
		"--branch not a name": {"pr", "checkout", "7", "--branch", "-x"},
	} {
		t.Run(name, func(t *testing.T) {
			lab := newCheckoutLab(t, headPR{owner: "o", branch: "feat/x"})

			if got := run(t, opts{api: lab.api.Server}, args...); got.code != output.Usage {
				t.Errorf("got %d %s", got.code, got.stderr)
			}
		})
	}
}

func gitDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
