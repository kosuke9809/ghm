package commands_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// mergedPull is a merged pull request as GitHub has it. commits are those that
// GitHub lists for it.
type mergedPull struct {
	number     int
	head       string
	headCommit string
	fork       bool
	commits    []string
}

// cleanLab is a clone of github.com/o/r on the branch main, which origin/main
// has. Its other branches start at base, the first commit.
type cleanLab struct {
	t    *testing.T
	base string
	prs  []mergedPull
	api  *fakeGraphQL
	// onQuery runs while GitHub answers.
	onQuery func()
}

var pullAlias = regexp.MustCompile(`p(\d+):pullRequest\(`)

func newCleanLab(t *testing.T) *cleanLab {
	t.Helper()
	githubRepo(t, []string{"config", "--global", "user.name", "t"}, []string{"config", "--global", "user.email", "t@example.com"},
		[]string{"symbolic-ref", "HEAD", "refs/heads/main"}, commitArgs("base"))
	lab := &cleanLab{t: t, base: gitOut(t, "rev-parse", "HEAD"), onQuery: func() {}}
	gitOut(t, "update-ref", "refs/remotes/origin/main", gitOut(t, "commit-tree", "-p", "HEAD", "-m", "main", "HEAD^{tree}"))
	gitOut(t, "merge", "-q", "--ff-only", "origin/main")
	lab.api = graphQL(t, func(c gqlCall) string {
		lab.onQuery()
		var fields []string
		for _, m := range pullAlias.FindAllStringSubmatch(c.Query, -1) {
			number, _ := strconv.Atoi(m[1])
			i := slices.IndexFunc(lab.prs, func(pr mergedPull) bool { return pr.number == number })
			var commits []string
			for _, oid := range lab.prs[i].commits {
				commits = append(commits, fmt.Sprintf(`{"commit":{"oid":%q}}`, oid))
			}
			fields = append(fields, fmt.Sprintf(`"p%d":{"commits":{"nodes":[%s]}}`, number, strings.Join(commits, ",")))
		}
		for name, head := range c.Variables {
			if name == "owner" || name == "repo" {
				continue
			}
			var nodes []string
			for _, pr := range lab.prs {
				if pr.head == head {
					nodes = append(nodes, fmt.Sprintf(`{"number":%d,"headRefOid":%q,"isCrossRepository":%t}`, pr.number, pr.headCommit, pr.fork))
				}
			}
			fields = append(fields, fmt.Sprintf(`"%s":{"nodes":[%s]}`, name, strings.Join(nodes, ",")))
		}
		return data(`{"repository":{"defaultBranchRef":{"name":"main"},` + strings.Join(fields, ",") + `}}`)
	})
	return lab
}

// branch makes a branch at base with commits of its own on top, and returns
// its commits, the newest last.
func (l *cleanLab) branch(name string, commits int) []string {
	l.t.Helper()
	at := l.base
	all := []string{at}
	for i := range commits {
		at = gitOut(l.t, "commit-tree", "-p", at, "-m", fmt.Sprintf("%s %d", name, i), l.base+"^{tree}")
		all = append(all, at)
	}
	gitOut(l.t, "update-ref", "refs/heads/"+name, at)
	return all
}

func (l *cleanLab) merged(number int, head, commit string) {
	l.prs = append(l.prs, mergedPull{number: number, head: head, headCommit: commit})
}

func (l *cleanLab) run(args ...string) result {
	l.t.Helper()
	got := run(l.t, opts{api: l.api.Server}, append([]string{"branch", "clean"}, args...)...)
	assertNoSecret(l.t, got)
	return got
}

func localBranches(t *testing.T) string {
	t.Helper()
	return gitOut(t, "for-each-ref", "--format=%(refname:short) %(objectname) %(symref)", "refs/heads")
}

func hasBranch(name string) bool {
	return exec.Command("git", "show-ref", "--verify", "-q", "refs/heads/"+name).Run() == nil
}

const unknownCommit = "1234567890123456789012345678901234567890"

func TestBranchCleanDeletesOnlyWhatIsMerged(t *testing.T) {
	const x = "feat/x"
	tests := []struct {
		name   string
		setup  func(*testing.T, *cleanLab)
		action string // "" when the branch is not listed
		number any
		reason string
	}{
		{"squash-merged pull request", func(_ *testing.T, l *cleanLab) {
			l.merged(7, x, l.branch(x, 2)[2])
		}, "deleted", 7.0, ""},
		{"pull request that went on after the branch", func(_ *testing.T, l *cleanLab) {
			l.merged(7, x, l.branch(x, 2)[2])
			l.branch(x, 1)
		}, "deleted", 7.0, ""},
		{"pull request updated on GitHub only", func(_ *testing.T, l *cleanLab) {
			l.prs = []mergedPull{{number: 7, head: x, headCommit: unknownCommit, commits: append(l.branch(x, 1), unknownCommit)}}
		}, "deleted", 7.0, ""},
		{"pull request with another history", func(_ *testing.T, l *cleanLab) {
			l.branch(x, 1)
			l.prs = []mergedPull{{number: 7, head: x, headCommit: unknownCommit, commits: []string{unknownCommit}}}
		}, "kept", 7.0, "new_commits"},
		{"new commits after the merge", func(_ *testing.T, l *cleanLab) {
			l.merged(7, x, l.branch(x, 2)[1])
		}, "kept", 7.0, "new_commits"},
		{"new commits that are pushed", func(t *testing.T, l *cleanLab) {
			commits := l.branch(x, 2)
			l.merged(7, x, commits[1])
			gitOut(t, "update-ref", "refs/remotes/origin/"+x, commits[2])
		}, "kept", 7.0, "new_commits"},
		{"older pull request of the name, and a newer one", func(_ *testing.T, l *cleanLab) {
			commits := l.branch(x, 2)
			l.merged(8, x, commits[2])
			l.merged(7, x, commits[1])
		}, "deleted", 8.0, ""},
		{"somebody's fork has a branch of the name", func(_ *testing.T, l *cleanLab) {
			l.branch(x, 1)
			l.prs = []mergedPull{{number: 7, head: x, headCommit: unknownCommit, commits: []string{unknownCommit}, fork: true}}
		}, "", nil, ""},
		{"other name on GitHub", func(t *testing.T, l *cleanLab) {
			l.merged(7, "theirs", l.branch(x, 1)[1])
			gitOut(t, "config", "branch."+x+".merge", "refs/heads/theirs")
		}, "deleted", 7.0, ""},
		{"follows main, from which a fork's pull request came", func(t *testing.T, l *cleanLab) {
			l.branch(x, 1)
			l.prs = []mergedPull{{number: 7, head: "main", headCommit: l.base, fork: true}}
			gitOut(t, "config", "branch."+x+".merge", "refs/heads/main")
		}, "", nil, ""},
		{"in the default branch", func(_ *testing.T, l *cleanLab) { l.branch(x, 0) }, "deleted", nil, ""},
		{"in the local default branch only", func(t *testing.T, l *cleanLab) {
			l.branch(x, 1)
			gitOut(t, "merge", "-q", "--no-edit", x)
		}, "", nil, ""},
		{"not merged", func(_ *testing.T, l *cleanLab) { l.branch(x, 1) }, "", nil, ""},
		{"not merged, but pushed", func(t *testing.T, l *cleanLab) {
			gitOut(t, "update-ref", "refs/remotes/origin/"+x, l.branch(x, 1)[1])
		}, "", nil, ""},
		{"not merged, but in the current branch", func(t *testing.T, l *cleanLab) {
			l.branch(x, 1)
			gitOut(t, "switch", "-q", "-c", "top", x)
			gitOut(t, "commit", "-q", "--allow-empty", "-m", "top")
		}, "", nil, ""},
		{"current branch", func(t *testing.T, l *cleanLab) {
			l.merged(7, x, l.branch(x, 1)[1])
			gitOut(t, "switch", "-q", x)
		}, "kept", 7.0, "current_branch"},
		{"current branch, in the default branch", func(t *testing.T, l *cleanLab) {
			l.branch(x, 0)
			gitOut(t, "switch", "-q", x)
		}, "kept", nil, "current_branch"},
		{"in another worktree", func(t *testing.T, l *cleanLab) {
			l.merged(7, x, l.branch(x, 1)[1])
			gitOut(t, "worktree", "add", "-q", "../other", x)
		}, "kept", 7.0, "in_worktree"},
		{"being rebased in another worktree", func(t *testing.T, l *cleanLab) {
			l.merged(7, x, l.branch(x, 1)[1])
			gitOut(t, "worktree", "add", "-q", "../other", x)
			if err := exec.Command("git", "-C", "../other", "rebase", "-q", "--exec", "false", "main").Run(); err == nil {
				t.Fatal("the rebase did not stop")
			}
		}, "kept", 7.0, "in_worktree"},
		{"being bisected here", func(t *testing.T, l *cleanLab) {
			commits := l.branch(x, 4)
			l.merged(7, x, commits[4])
			gitOut(t, "switch", "-q", x)
			gitOut(t, "bisect", "start", commits[4], commits[0])
		}, "kept", 7.0, "in_worktree"},
		{"other name for main", func(t *testing.T, _ *cleanLab) {
			gitOut(t, "symbolic-ref", "refs/heads/"+x, "refs/heads/main")
		}, "", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lab := newCleanLab(t)
			tt.setup(t, lab)
			lab.merged(90, "main", gitOut(t, "rev-parse", "main"))
			oid, before := gitOut(t, "rev-parse", x), localBranches(t)

			dry := lab.run("--dry-run")
			unchanged := localBranches(t) == before
			got := lab.run("--yes", "--json")

			if got.code != output.OK || dry.code != output.OK || !unchanged {
				t.Fatalf("got %d %s, dry run %d %s, which left the branches alone: %t", got.code, got.stderr, dry.code, dry.stderr, unchanged)
			}
			if want := tt.action != "deleted"; hasBranch(x) != want || strings.Contains(dry.stdout, "git branch -D -- "+x) == want {
				t.Errorf("%s exists: %t, dry run: %s%s", x, hasBranch(x), dry.stdout, dry.stderr)
			}
			if !hasBranch("main") {
				t.Error("the default branch is gone")
			}
			rows := decode[[]map[string]any](t, got.stdout)
			i := slices.IndexFunc(rows, func(row map[string]any) bool { return row["branch"] == x })
			if tt.action == "" {
				if i >= 0 || strings.Contains(dry.stderr, x+" ") {
					t.Errorf("lists %s: %s%s", x, got.stdout, dry.stderr)
				}
				return
			}
			if i < 0 {
				t.Fatalf("does not list %s: %s", x, got.stdout)
			}
			row := rows[i]
			if row["action"] != tt.action || row["oid"] != oid || row["pullRequest"] != tt.number || row["reason"] != tt.reason {
				t.Errorf("got %v", row)
			}
			if inWorktree := tt.reason == "in_worktree"; (row["worktree"] != "") != inWorktree {
				t.Errorf("worktree = %q", row["worktree"])
			}
		})
	}
}

func TestBranchCleanSaysHowToGetABranchBack(t *testing.T) {
	for title, tt := range map[string][2]string{
		"plain":         {"feat/x", "feat/x"},
		"shell in name": {"$(touch${IFS}pwned);it's", `'$(touch${IFS}pwned);it'\''s'`},
	} {
		t.Run(title, func(t *testing.T) {
			name, word := tt[0], tt[1]
			lab := newCleanLab(t)
			oid := lab.branch(name, 1)[1]
			lab.merged(7, name, oid)

			got := lab.run("--yes")

			restore := "git branch " + word + " " + oid
			if want := "deleted " + name + " (pull request #7 is merged); to get it back: " + restore + "\n"; got.code != output.OK || got.stdout != want {
				t.Fatalf("got %d %q %s, want %q", got.code, got.stdout, got.stderr, want)
			}
			if hasBranch(name) {
				t.Fatal("the branch is still there")
			}
			_, command, _ := strings.Cut(strings.TrimSpace(got.stdout), "back: ")
			if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if at := gitOut(t, "rev-parse", "refs/heads/"+name); at != oid {
				t.Errorf("it came back at %s, want %s", at, oid)
			}
			if _, err := os.Stat("pwned"); err == nil {
				t.Error("the branch name ran as a command")
			}
		})
	}
}

func TestBranchCleanLogsWhatItDeleted(t *testing.T) {
	lab := newCleanLab(t)
	x, y := lab.branch("x", 1)[1], lab.branch("y", 1)[1]
	lab.merged(7, "x", x)
	lab.merged(8, "y", y)

	lab.run("--dry-run")
	if log := auditLog(t); len(log) != 0 {
		t.Errorf("the dry run logged %v", log)
	}
	lab.run("--yes")
	lab.run("--yes")

	log := auditLog(t)
	if len(log) != 1 || log[0]["repo"] != "o/r" || log[0]["target"] != "x@"+x+" y@"+y || log[0]["error"] != nil {
		t.Errorf("log = %v", log)
	}
}

func TestBranchCleanNeedsConsent(t *testing.T) {
	lab := newCleanLab(t)
	lab.branch("x", 0)

	got := lab.run("--json")

	if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "confirmation_required" || !hasBranch("x") {
		t.Errorf("got %d %v", got.code, e)
	}
}

func TestBranchCleanDryRunIsWhatRuns(t *testing.T) {
	const odd = "$(touch${IFS}pwned);it's"
	lab := newCleanLab(t)
	lab.merged(7, odd, lab.branch(odd, 1)[1])
	lab.branch("plain", 0)
	lab.merged(8, "busy", lab.branch("busy", 1)[1])
	lab.branch("work", 1)
	gitOut(t, "switch", "-q", "busy")

	got := lab.run("--dry-run")
	asJSON := lab.run("--dry-run", "--json")

	var commands [][]string
	for _, op := range decode[struct{ Operations []struct{ Command []string } }](t, asJSON.stdout).Operations {
		commands = append(commands, op.Command)
	}
	if want := [][]string{{"git", "branch", "-D", "--", odd}, {"git", "branch", "-D", "--", "plain"}}; !reflect.DeepEqual(commands, want) {
		t.Errorf("JSON plan = %q, want %q", commands, want)
	}
	if !strings.Contains(got.stderr, "kept busy") || !strings.Contains(got.stdout, "# pull request #7 is merged, at ") {
		t.Errorf("got %q %q", got.stdout, got.stderr)
	}
	if out, err := exec.Command("sh", "-ec", got.stdout).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat("pwned"); err == nil {
		t.Error("the branch name ran as a command")
	}
	if again := lab.run("--dry-run"); again.stdout != "no merged branches to delete\n" || !hasBranch("work") || !hasBranch("busy") {
		t.Errorf("the plan left %q, and %s", again.stdout, localBranches(t))
	}
}

func TestBranchCleanWithNothingToDelete(t *testing.T) {
	lab := newCleanLab(t)
	lab.branch("work", 1)

	for _, tt := range []struct {
		args           []string
		stdout, stderr string
	}{
		{[]string{"--yes"}, "", "no merged branches to delete\n"},
		{[]string{"--yes", "--json"}, "[]\n", ""},
		{[]string{"--dry-run", "--json"}, `{"operations":[]}` + "\n", ""},
	} {
		if got := lab.run(tt.args...); got.code != output.OK || got.stdout != tt.stdout || got.stderr != tt.stderr {
			t.Errorf("%v: got %d %q %q", tt.args, got.code, got.stdout, got.stderr)
		}
	}
	if log := auditLog(t); len(log) != 0 {
		t.Errorf("log = %v", log)
	}
}

func TestBranchCleanAsksAboutManyBranchesAtOnce(t *testing.T) {
	lab := newCleanLab(t)
	for i := range 99 {
		lab.branch(fmt.Sprintf("b%02d", i), 0)
	}
	lab.merged(7, "squashed", lab.branch("squashed", 1)[1])

	got := lab.run("--yes", "--json", "branch")

	if rows := decode[[]any](t, got.stdout); len(rows) != 100 || localBranches(t) != "main "+gitOut(t, "rev-parse", "main") {
		t.Errorf("deleted %d, left\n%s", len(rows), localBranches(t))
	}
	if n := len(lab.api.Calls()); n != 3 {
		t.Errorf("sent %d requests for 101 branches, want 3", n)
	}
	for _, c := range lab.api.Calls() {
		if strings.Contains(c.Query, "squashed") {
			t.Error("a branch name is in the text of the query")
		}
	}
}

func TestBranchCleanKeepsABranchThatMovesMeanwhile(t *testing.T) {
	lab := newCleanLab(t)
	lab.branch("also", 0)
	lab.merged(7, "x", lab.branch("x", 1)[1])
	var moved string
	lab.onQuery = func() { moved = lab.branch("x", 3)[3] }

	got := lab.run("--yes", "--json", "branch,action,reason")

	want := `[{"branch":"also","action":"deleted","reason":""},{"branch":"x","action":"kept","reason":"git_refused"}]` + "\n"
	if got.code != output.OK || got.stdout != want || !strings.Contains(got.stderr, "could not delete x") {
		t.Errorf("got %d %s%s", got.code, got.stdout, got.stderr)
	}
	if at := gitOut(t, "rev-parse", "x"); at != moved {
		t.Errorf("x is at %s, want %s", at, moved)
	}
}

func TestBranchCleanWithoutTheDefaultBranchOfARemote(t *testing.T) {
	lab := newCleanLab(t)
	gitOut(t, "update-ref", "-d", "refs/remotes/origin/main")
	lab.branch("plain", 0)
	lab.merged(7, "x", lab.branch("x", 1)[1])

	got := lab.run("--yes")

	if got.code != output.OK || hasBranch("x") || !hasBranch("plain") || !strings.Contains(got.stderr, "only merged pull requests count") {
		t.Errorf("got %d %s%s", got.code, got.stdout, got.stderr)
	}
}

func TestBranchCleanOutsideAGitRepository(t *testing.T) {
	newCleanLab(t)
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(gitDir(t)))

	got := run(t, opts{}, "branch", "clean", "--yes", "-R", "o/r", "--json")

	if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "not_git_repository" {
		t.Errorf("got %d %v", got.code, e)
	}
}

func TestBranchCleanSaysWhatItWouldDeleteBeforeItAsks(t *testing.T) {
	lab := newCleanLab(t)
	lab.merged(7, "feat/x", lab.branch("feat/x", 1)[1])
	lab.merged(8, "feat/y", lab.branch("feat/y", 1)[1])
	question := "Delete from this repository:\n  feat/x (pull request #7 is merged)\n  feat/y (pull request #8 is merged)\n" +
		"This prints how to get each one back. Continue? [y/N] "

	no := run(t, opts{api: lab.api.Server, interactive: true, stdin: "n\n"}, "branch", "clean")

	if no.code != output.Usage || no.stderr != question+"cancelled\n" || !hasBranch("feat/x") || !hasBranch("feat/y") {
		t.Fatalf("got %d %q, branches:\n%s", no.code, no.stderr, localBranches(t))
	}

	yes := run(t, opts{api: lab.api.Server, interactive: true, stdin: "y\n"}, "branch", "clean")

	if yes.code != output.OK || yes.stderr != question || hasBranch("feat/x") || hasBranch("feat/y") {
		t.Errorf("got %d %q, branches:\n%s", yes.code, yes.stderr, localBranches(t))
	}
}

func TestBranchCleanAsksNothingWhenThereIsNothingToDelete(t *testing.T) {
	lab := newCleanLab(t)

	got := run(t, opts{api: lab.api.Server, interactive: true}, "branch", "clean")

	if got.code != output.OK || strings.Contains(got.stderr, "Continue?") {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}
