package commands_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// syncLab is a clone of github.com/o/r on the branch feat/x of pull request #7
// into main. main has a.txt and b.txt. The pull request changes the second line
// of a.txt in its first commit, and adds f.txt in its second. Nobody has
// changed main since, until onMain.
type syncLab struct {
	*checkoutLab
	start       string // the pull request's head
	owner, head string // of the pull request's branch
	state, pull string // PR state, and more fields of it
	onQuery     func()
}

const ours, theirs = "one\nfeature\nthree\n", "one\nmain\nthree\n"

// newSyncLab puts the pull request's branch at owner's head.
func newSyncLab(t *testing.T, owner, head string) *syncLab {
	t.Helper()
	githubRepo(t, []string{"remote", "set-url", "origin", "git@github.com:o/r.git"}, []string{"config", "--global", "user.name", "t"},
		[]string{"config", "--global", "user.email", "t@example.com"}, []string{"config", "ghm.base-repo", "o/r"}, []string{"symbolic-ref", "HEAD", "refs/heads/main"})
	lab := &syncLab{checkoutLab: &checkoutLab{t: t, root: gitHubOverSSH(t)}, owner: owner, head: head, state: "OPEN", onQuery: func() {}}
	lab.commit(map[string]string{"a.txt": "one\ntwo\nthree\n", "b.txt": "b\n", ".gitignore": ".env\n"})
	gitOut(t, "push", "-q", "-u", "origin", "main")
	gitOut(t, "clone", "-q", filepath.Join(lab.root, "o", "r.git"), lab.seed())
	gitOut(t, "switch", "-q", "-c", "feat/x")
	lab.commit(map[string]string{"a.txt": ours})
	lab.start = lab.commit(map[string]string{"f.txt": "f\n"})
	gitOut(t, "push", "-q", "git@github.com:"+owner+"/r.git", "HEAD:refs/heads/"+head)
	if owner == "o" {
		gitOut(t, "fetch", "-q", "origin")
		gitOut(t, "branch", "-q", "--set-upstream-to=origin/"+head)
	} else {
		for _, key := range []string{"remote", "pushRemote"} {
			gitOut(t, "config", "branch.feat/x."+key, "git@github.com:"+owner+"/r.git")
		}
		gitOut(t, "config", "branch.feat/x.merge", "refs/heads/"+head)
	}
	// GitHub changes a pull request's headRefOid only some seconds after a push.
	lab.api = graphQL(t, func(c gqlCall) string {
		if strings.Contains(c.Query, "pullRequests(headRefName:") {
			return data(fmt.Sprintf(`{"repository":{"pullRequests":{"nodes":[{"number":7,"state":"OPEN","headRepositoryOwner":{"login":%q}}]}}}`, owner))
		}
		answer := data(fmt.Sprintf(`{"repository":{"pullRequest":{"number":7,"url":"https://github.com/o/r/pull/7","state":%q,"headRefName":%q,"headRefOid":%q,"headRef":{"target":{"oid":%q}},`+
			`"headRepository":{"name":"r"},"headRepositoryOwner":{"login":%q},"baseRefName":"main","baseRef":{"target":{"oid":%q}}%s}}}`,
			lab.state, head, lab.start, lab.pushed(), owner, lab.remoteRef("o", "refs/heads/main"), lab.pull))
		lab.onQuery()
		return answer
	})
	return lab
}

func (l *syncLab) seed() string { return filepath.Join(l.root, "seed") }

// commit commits files in the clone.
func (l *syncLab) commit(files map[string]string) string { return l.commitIn(".", files) }

func (l *syncLab) commitIn(dir string, files map[string]string) string {
	l.t.Helper()
	for name, content := range files {
		writeFile(l.t, filepath.Join(dir, name), content)
		gitOut(l.t, "-C", dir, "add", "-f", name)
	}
	gitOut(l.t, "-C", dir, "commit", "-q", "--allow-empty", "-m", fmt.Sprint(files))
	return gitOut(l.t, "-C", dir, "rev-parse", "HEAD")
}

// onMain has someone else push files to main, and returns the commit.
func (l *syncLab) onMain(files map[string]string) string {
	l.t.Helper()
	oid := l.commitIn(l.seed(), files)
	gitOut(l.t, "-C", l.seed(), "push", "-q", "origin", "main")
	return oid
}

// onPR has someone else push a commit to the pull request.
func (l *syncLab) onPR() string {
	l.t.Helper()
	other, url := filepath.Join(l.root, "other"), filepath.Join(l.root, l.owner, "r.git")
	gitOut(l.t, "clone", "-q", "-b", l.head, url, other)
	oid := l.commitIn(other, map[string]string{"theirs.txt": "x\n"})
	gitOut(l.t, "-C", other, "push", "-q", "origin", l.head)
	return oid
}

// pushed is the head of the pull request on GitHub.
func (l *syncLab) pushed() string { return l.remoteRef(l.owner, "refs/heads/"+l.head) }

func (l *syncLab) sync(args ...string) result {
	l.t.Helper()
	got := run(l.t, opts{api: l.api.Server}, append([]string{"pr", "sync"}, args...)...)
	assertNoSecret(l.t, got)
	return got
}

// synced runs pr sync --json, which has to succeed, and returns its object.
func (l *syncLab) synced(args ...string) map[string]any {
	l.t.Helper()
	got := l.sync(append(args, "--json")...)
	if got.code != output.OK {
		l.t.Fatalf("pr sync %v: got %d %s", args, got.code, got.stderr)
	}
	return decode[map[string]any](l.t, got.stdout)
}

// refused runs pr sync --json, which has to fail with code and kind.
func (l *syncLab) refused(code output.ExitCode, kind string, args ...string) map[string]any {
	l.t.Helper()
	got := l.sync(append(args, "--json")...)
	e := jsonError(l.t, got.stderr)
	if got.code != code || e["kind"] != kind || got.stdout != "" {
		l.t.Fatalf("pr sync %v: got %d %v %q, want %d %s", args, got.code, e, got.stdout, code, kind)
	}
	return e
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func isAncestor(commit, descendant string) bool {
	return exec.Command("git", "merge-base", "--is-ancestor", commit, descendant).Run() == nil
}

// ignored is an uncommitted file that git does not mention in its status.
func ignored(t *testing.T) { writeFile(t, ".env", "SECRET=mine\n") }

func TestPRSyncTakesInTheBase(t *testing.T) {
	tests := []struct {
		name         string
		user, repo   string // pr.sync in the two config files
		args         []string
		action       string
		wantSubjects int // commits since main
	}{
		{"merges by default", "", "", nil, "merged", 3},
		{"--rebase", "", "", []string{"--rebase"}, "rebased", 2},
		{"config of the repository", "merge", "rebase", nil, "rebased", 2},
		{"config of the user", "rebase", "", nil, "rebased", 2},
		{"--rebase=false over the config", "", "rebase", []string{"--rebase=false"}, "merged", 3},
	}
	for _, tt := range tests {
		for _, push := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, push %t", tt.name, push), func(t *testing.T) {
				lab := newSyncLab(t, "o", "feat/x")
				if tt.user != "" {
					writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "ghm", "config.yml"), "pr:\n  sync: "+tt.user+"\n")
				}
				if tt.repo != "" {
					writeFile(t, ".ghm.yml", "pr:\n  sync: "+tt.repo+"\n")
				}
				base := lab.onMain(map[string]string{"m.txt": "m\n"})
				ignored(t)
				writeFile(t, "notes.txt", "untracked\n")
				args := tt.args
				if push {
					args = append(args, "--push")
				}

				got := lab.synced(args...)

				head := gitOut(t, "rev-parse", "HEAD")
				want := map[string]any{"number": 7.0, "url": "https://github.com/o/r/pull/7", "branch": "feat/x", "action": tt.action,
					"baseRefName": "main", "baseRefOid": base, "headRefOid": head, "previousOid": lab.start, "pushed": push}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("got %v, want %v", got, want)
				}
				if currentBranchOf(t) != "feat/x" || !isAncestor(base, "HEAD") || readFile(t, "a.txt") != ours || readFile(t, "m.txt") != "m\n" || readFile(t, "f.txt") != "f\n" {
					t.Errorf("feat/x lacks something: %s", gitOut(t, "log", "--oneline", "--all"))
				}
				if subjects := strings.Split(gitOut(t, "log", "--format=%s", base+"..HEAD"), "\n"); len(subjects) != tt.wantSubjects || (tt.action == "merged" && subjects[0] != "Merge branch 'main' into feat/x") {
					t.Errorf("commits %q", subjects)
				}
				if readFile(t, ".env") != "SECRET=mine\n" || readFile(t, "notes.txt") != "untracked\n" {
					t.Error("an untracked file changed")
				}
				wantPushed := lab.start
				if push {
					wantPushed = head
				}
				if at := lab.pushed(); at != wantPushed {
					t.Errorf("the pull request is at %s, want %s", at, wantPushed)
				}
				if !push {
					if log := auditLog(t); len(log) != 0 {
						t.Errorf("a local run logged %v", log)
					}
					return
				}
				log := auditLog(t)
				if len(log) != 1 || log[0]["repo"] != "o/r" || log[0]["target"] != "#7" || log[0]["error"] != nil ||
					!reflect.DeepEqual(log[0]["result"], map[string]any{"url": "https://github.com/o/r/pull/7"}) {
					t.Errorf("log = %v", log)
				}

				if again := lab.synced(args...); again["action"] != "unchanged" || again["pushed"] != false || len(auditLog(t)) != 1 {
					t.Errorf("a second run did %v", again)
				}
			})
		}
	}
}

func TestPRSyncStopsOnAConflictAndGoesOn(t *testing.T) {
	for _, mode := range []struct {
		name            string
		args            []string
		operation, left string
		byHand          []string
	}{
		{"merge", nil, "merge", "MERGE_HEAD", []string{"commit", "-q", "--no-edit"}},
		{"rebase", []string{"--rebase"}, "rebase", "rebase-merge", []string{"-c", "core.editor=true", "rebase", "--continue"}},
	} {
		for _, byHand := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, finished by hand %t", mode.name, byHand), func(t *testing.T) {
				lab := newSyncLab(t, "o", "feat/x")
				base := lab.onMain(map[string]string{"a.txt": theirs})

				e := lab.refused(output.Conflict, "conflict", append(mode.args, "--push")...)

				if !reflect.DeepEqual(e["files"], []any{"a.txt"}) || e["operation"] != mode.operation || e["number"] != 7.0 {
					t.Errorf("error = %v", e)
				}
				if s := readFile(t, "a.txt"); !strings.Contains(s, "<<<<<<<") || !strings.Contains(s, "feature") || !strings.Contains(s, "main") {
					t.Errorf("the conflict is not in the working tree:\n%s", s)
				}
				if _, err := os.Stat(gitOut(t, "rev-parse", "--git-path", mode.left)); err != nil {
					t.Error(err)
				}

				if again := lab.refused(output.Conflict, "conflict", "--push"); !reflect.DeepEqual(again["files"], []any{"a.txt"}) {
					t.Errorf("unresolved: %v", again)
				}
				gitOut(t, "add", "a.txt")
				if staged := lab.refused(output.Conflict, "conflict", "--push"); !reflect.DeepEqual(staged["files"], []any{"a.txt"}) || !strings.Contains(staged["message"].(string), "markers") {
					t.Errorf("staged with the markers: %v", staged)
				}
				if lab.pushed() != lab.start || len(auditLog(t)) != 0 {
					t.Error("it pushed, or logged a push")
				}

				writeFile(t, "a.txt", "one\nboth\nthree\n")
				gitOut(t, "add", "a.txt")
				args, action := []string{"--push"}, map[string]string{"merge": "merged", "rebase": "rebased"}[mode.name]
				if byHand {
					gitOut(t, mode.byHand...)
					args, action = append(mode.args, "--push"), "unchanged"
				}
				got := lab.synced(args...)

				head := gitOut(t, "rev-parse", "HEAD")
				if got["action"] != action || got["pushed"] != true || lab.pushed() != head || currentBranchOf(t) != "feat/x" {
					t.Errorf("got %v, pushed %s, want %s", got, lab.pushed(), head)
				}
				if !isAncestor(base, "HEAD") || readFile(t, "a.txt") != "one\nboth\nthree\n" || gitOut(t, "status", "--porcelain") != "" {
					t.Errorf("left %s", gitOut(t, "status", "--porcelain"))
				}
				if message := gitOut(t, "log", "--format=%B", base+"..HEAD"); !byHand && strings.Contains(message, "#") {
					t.Errorf("git's comments are in the message:\n%s", message)
				}
			})
		}
	}
}

func TestPRSyncStopsAtEachCommitOfARebase(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	lab.commit(map[string]string{"b.txt": "feature\n"})
	base := lab.onMain(map[string]string{"a.txt": theirs, "b.txt": "main\n"})

	for _, file := range []string{"a.txt", "b.txt"} {
		if e := lab.refused(output.Conflict, "conflict", "--rebase"); !reflect.DeepEqual(e["files"], []any{file}) {
			t.Errorf("error = %v, want a conflict in %s", e, file)
		}
		writeFile(t, file, "solved\n")
		gitOut(t, "add", file)
	}

	if got := lab.synced(); got["action"] != "rebased" || got["pushed"] != false || gitOut(t, "rev-list", "--count", base+"..HEAD") != "3" {
		t.Errorf("got %v", got)
	}
}

func TestPRSyncTakesInABaseThatMovedOn(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	lab.onMain(map[string]string{"a.txt": theirs})
	lab.refused(output.Conflict, "conflict")
	writeFile(t, "a.txt", "solved\n")
	gitOut(t, "add", "a.txt")
	base := lab.onMain(map[string]string{"m.txt": "m\n"})

	if got := lab.synced("--push"); got["baseRefOid"] != base || !isAncestor(base, "HEAD") || lab.pushed() != got["headRefOid"] {
		t.Errorf("got %v", got)
	}
}

// snapshot is state plus what operation is in progress.
func (l *syncLab) snapshot() string {
	l.t.Helper()
	s := l.checkoutLab.state()
	for _, name := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "rebase-merge"} {
		_, err := os.Stat(gitOut(l.t, "rev-parse", "--git-path", name))
		s += fmt.Sprintf("\n%s %t", name, err == nil)
	}
	return s
}

func TestPRSyncRefusesAndChangesNothing(t *testing.T) {
	both := [][]string{nil, {"--rebase"}}
	tests := []struct {
		name  string
		modes [][]string
		setup func(*testing.T, *syncLab)
		kind  string
		files []any
	}{
		{"unstaged change to a file that main changed", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"b.txt": "main\n"})
			writeFile(t, "b.txt", "mine\n")
		}, "sync_refused", nil},
		{"unstaged change to a file that main changed, with autostash", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"b.txt": "main\n"})
			writeFile(t, "b.txt", "mine\n")
			gitOut(t, "config", "merge.autoStash", "true")
			gitOut(t, "config", "rebase.autoStash", "true")
		}, "sync_refused", nil},
		{"staged change to a file that main changed", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"b.txt": "main\n"})
			writeFile(t, "b.txt", "mine\n")
			gitOut(t, "add", "b.txt")
		}, "sync_refused", nil},
		{"change to another file, for a rebase", [][]string{{"--rebase"}}, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"m.txt": "m\n"})
			writeFile(t, "b.txt", "mine\n")
		}, "sync_refused", nil},
		{"ignored file that main adds", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{".env": "main\n"})
			ignored(t)
		}, "files_in_the_way", []any{".env"}},
		{"untracked file that main adds", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"new.txt": "main\n"})
			writeFile(t, "new.txt", "mine\n")
		}, "files_in_the_way", []any{"new.txt"}},
		{"ignored file where main has a directory", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{".env/x": "main\n"})
			ignored(t)
		}, "files_in_the_way", []any{".env"}},
		{"ignored file in a directory where main has a file", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"dir": "main\n"})
			writeFile(t, "dir/.env", "mine\n")
		}, "files_in_the_way", []any{"dir/.env"}},
		{"ignored file that the branch stopped tracking and main has", [][]string{{"--rebase"}}, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{".env": "main\n"})
			gitOut(t, "fetch", "-q", "origin")
			gitOut(t, "merge", "-q", "--no-edit", "origin/main")
			gitOut(t, "rm", "-q", ".env")
			gitOut(t, "commit", "-q", "-m", "untrack")
			l.onMain(map[string]string{"m.txt": "m\n"})
			ignored(t)
		}, "files_in_the_way", []any{".env"}},
		{"ignored file that an earlier commit of the branch had", [][]string{{"--rebase"}}, func(t *testing.T, l *syncLab) {
			l.commit(map[string]string{".env": "by mistake\n"})
			gitOut(t, "rm", "-q", ".env")
			gitOut(t, "commit", "-q", "-m", "untrack")
			l.onMain(map[string]string{"m.txt": "m\n"})
			ignored(t)
		}, "files_in_the_way", []any{".env"}},
		{"cherry-pick in progress", both, func(t *testing.T, l *syncLab) {
			other := l.onMain(map[string]string{"a.txt": theirs})
			gitOut(t, "fetch", "-q", "origin")
			_ = exec.Command("git", "cherry-pick", other).Run()
		}, "operation_in_progress", nil},
		{"cherry-pick in progress, between two commits", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"a.txt": theirs})
			l.onMain(map[string]string{"m.txt": "m\n"})
			gitOut(t, "fetch", "-q", "origin")
			_ = exec.Command("git", "cherry-pick", "origin/main~2..origin/main").Run()
			writeFile(t, "a.txt", "solved\n")
			gitOut(t, "commit", "-q", "-a", "-m", "solved")
		}, "operation_in_progress", nil},
		{"merge of another branch, resolved", both, func(t *testing.T, l *syncLab) {
			gitOut(t, "switch", "-q", "-c", "other", "main")
			l.commit(map[string]string{"a.txt": theirs})
			gitOut(t, "switch", "-q", "feat/x")
			_ = exec.Command("git", "merge", "other").Run()
			writeFile(t, "a.txt", "solved\n")
			gitOut(t, "add", "a.txt")
		}, "operation_in_progress", nil},
		{"rebase that the user stopped for an edit", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"m.txt": "m\n"})
			gitOut(t, "fetch", "-q", "origin")
			_ = exec.Command("git", "rebase", "--exec", "false", "origin/main").Run()
		}, "operation_in_progress", nil},
		{"pull request with commits from someone else", both, func(_ *testing.T, l *syncLab) {
			l.onMain(map[string]string{"m.txt": "m\n"})
			l.onPR()
		}, "behind", nil},
		{"pull request with commits from someone else, which git fetched", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"m.txt": "m\n"})
			l.onPR()
			gitOut(t, "fetch", "-q", "origin")
		}, "behind", nil},
		{"commits amended, then a plain push", [][]string{{"--push"}}, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"m.txt": "m\n"})
			gitOut(t, "commit", "-q", "--amend", "-m", "amended")
		}, "rewritten", nil},
		{"closed pull request", both, func(_ *testing.T, l *syncLab) { l.state = "MERGED" }, "not_open", nil},
		{"pull request in a stack", both, func(_ *testing.T, l *syncLab) {
			l.onMain(map[string]string{"m.txt": "m\n"})
			l.pull = `,"stack":{"number":3,"baseRefName":"main"}`
		}, "in_stack", nil},
		{"branch in two worktrees", both, func(t *testing.T, l *syncLab) {
			l.onMain(map[string]string{"m.txt": "m\n"})
			gitOut(t, "worktree", "add", "-q", "--force", "../other", "feat/x")
		}, "checked_out_elsewhere", nil},
	}
	for _, tt := range tests {
		for _, mode := range tt.modes {
			t.Run(fmt.Sprint(tt.name, mode), func(t *testing.T) {
				lab := newSyncLab(t, "o", "feat/x")
				tt.setup(t, lab)
				before, pushed := lab.snapshot(), lab.pushed()

				e := lab.refused(output.Unmet, tt.kind, mode...)

				if after := lab.snapshot(); after != before || lab.pushed() != pushed {
					t.Errorf("changed\n%s\nto\n%s", before, after)
				}
				if tt.files != nil && !reflect.DeepEqual(e["files"], tt.files) {
					t.Errorf("files = %v, want %v", e["files"], tt.files)
				}
				if e["message"] == "" || e["hint"] == "" {
					t.Errorf("error = %v", e)
				}
			})
		}
	}
}

func TestPRSyncKeepsUncommittedChangesThatAreNotInTheWay(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	lab.onMain(map[string]string{"m.txt": "m\n"})
	writeFile(t, "b.txt", "mine\n")

	if got := lab.synced("--push"); got["action"] != "merged" || readFile(t, "b.txt") != "mine\n" || gitOut(t, "status", "--porcelain") != "M b.txt" {
		t.Errorf("got %v, status %q", got, gitOut(t, "status", "--porcelain"))
	}
}

func TestPRSyncOnNoBranch(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	gitOut(t, "switch", "-q", "--detach")

	lab.refused(output.Usage, "detached_head")
}

func TestPRSyncForcesOnlyOverTheCommitItSaw(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	lab.onMain(map[string]string{"m.txt": "m\n"})
	var theirs string
	lab.onQuery = func() { theirs = lab.onPR() }

	e := lab.refused(output.Unmet, "push_failed", "--rebase", "--push")

	if lab.pushed() != theirs || !strings.Contains(e["message"].(string), "rejected") {
		t.Errorf("the pull request is at %s, want %s: %v", lab.pushed(), theirs, e)
	}
	if log := auditLog(t); len(log) != 1 || log[0]["error"] != "push_failed" {
		t.Errorf("log = %v", log)
	}
}

func TestPRSyncPushesAfterSeveralRebases(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	for i := range 2 {
		lab.onMain(map[string]string{fmt.Sprintf("m%d.txt", i): "m\n"})
		lab.synced("--rebase")
	}

	if got := lab.synced("--rebase", "--push"); got["action"] != "unchanged" || lab.pushed() != gitOut(t, "rev-parse", "HEAD") {
		t.Errorf("got %v", got)
	}
}

func TestPRSyncPushesTwiceInARow(t *testing.T) {
	for _, mode := range []string{"--rebase=false", "--rebase"} {
		t.Run(mode, func(t *testing.T) {
			lab := newSyncLab(t, "o", "feat/x")
			for i := range 2 {
				lab.onMain(map[string]string{fmt.Sprintf("m%d.txt", i): "m\n"})

				if got := lab.synced(mode, "--push"); got["pushed"] != true || lab.pushed() != gitOut(t, "rev-parse", "HEAD") {
					t.Errorf("run %d: got %v", i, got)
				}
			}
		})
	}
}

func TestPRSyncLeavesOtherBranchesAlone(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	gitOut(t, "config", "rebase.updateRefs", "true")
	gitOut(t, "branch", "part", "HEAD~1")
	part := gitOut(t, "rev-parse", "part")
	lab.onMain(map[string]string{"m.txt": "m\n"})

	lab.synced("--rebase")

	if at := gitOut(t, "rev-parse", "part"); at != part {
		t.Errorf("part moved to %s", at)
	}
}

func TestPRSyncOfAForkPullsFromTheBaseAndPushesToTheFork(t *testing.T) {
	const odd = "$(touch${IFS}pwned);it's"
	for _, origin := range []string{"o", "alice"} {
		t.Run("origin is "+origin, func(t *testing.T) {
			lab := newSyncLab(t, "alice", odd)
			gitOut(t, "remote", "set-url", "origin", "git@github.com:"+origin+"/r.git")
			base := lab.onMain(map[string]string{"m.txt": "m\n"})
			mainOfO := lab.remoteRef("o", "refs/heads/main")

			got := lab.synced("--push")

			if got["baseRefOid"] != base || !isAncestor(base, "HEAD") || lab.pushed() != gitOut(t, "rev-parse", "HEAD") {
				t.Errorf("got %v", got)
			}
			if lab.remoteRef("o", "refs/heads/main") != mainOfO || lab.remoteRef("o", "refs/heads/"+odd) != "" {
				t.Error("it pushed to the base repository")
			}
			if _, err := os.Stat("pwned"); err == nil {
				t.Error("the branch name ran as a command")
			}
		})
	}
}

func TestPRSyncDryRunIsWhatRuns(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		ops  []string
	}{
		{"merge", nil, []string{"fetch", "merge"}},
		{"merge and push", []string{"--push"}, []string{"fetch", "merge", "push"}},
		{"rebase and push", []string{"--rebase", "--push"}, []string{"fetch", "-c", "push"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lab := newSyncLab(t, "o", "feat/x")
			base := lab.onMain(map[string]string{"m.txt": "m\n"})
			before := lab.snapshot()

			plan := lab.sync(append(tt.args, "--dry-run")...)
			asJSON := lab.sync(append(tt.args, "--dry-run", "--json")...)

			if plan.code != output.OK || lab.snapshot() != before || lab.pushed() != lab.start || len(auditLog(t)) != 0 {
				t.Fatalf("got %d %s, or the dry run changed something", plan.code, plan.stderr)
			}
			var ops []string
			for _, op := range decode[struct{ Operations []struct{ Command []string } }](t, asJSON.stdout).Operations {
				ops = append(ops, op.Command[1])
			}
			if !slices.Equal(ops, tt.ops) || strings.Count(plan.stdout, "\n") != len(ops) {
				t.Errorf("plan %q for\n%s", ops, plan.stdout)
			}

			if out, err := exec.Command("sh", "-ec", plan.stdout).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}

			byHand := lab.snapshot()
			if got := lab.synced(tt.args...); got["action"] != "unchanged" || got["pushed"] != false || lab.snapshot() != byHand || !isAncestor(base, "HEAD") {
				t.Errorf("the plan left something to do: %v", got)
			}
		})
	}
}

func TestPRSyncDryRunInTheMiddleOfAMerge(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	lab.onMain(map[string]string{"a.txt": theirs})
	lab.refused(output.Conflict, "conflict")
	lab.refused(output.Conflict, "conflict", "--dry-run")
	writeFile(t, "a.txt", "solved\n")
	gitOut(t, "add", "a.txt")
	lab.onMain(map[string]string{"m.txt": "m\n"})

	got := lab.sync("--push", "--dry-run")

	if got.code != output.OK || strings.Count(got.stdout, "git ") != 3 || !strings.Contains(got.stdout, "git commit --no-edit") {
		t.Errorf("got %d %s%s", got.code, got.stdout, got.stderr)
	}
}

func TestPRSyncWhenAHookRefusesTheCommit(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	lab.onMain(map[string]string{"m.txt": "m\n"})
	hook := filepath.Join(".git", "hooks", "commit-msg")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho no ticket >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if e := lab.refused(output.Unmet, "not_committed", "--push"); !strings.Contains(e["message"].(string), "no ticket") {
			t.Errorf("error = %v", e)
		}
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}

	if got := lab.synced("--push"); got["action"] != "merged" || lab.pushed() != got["headRefOid"] {
		t.Errorf("got %v", got)
	}
}

func TestPRSyncText(t *testing.T) {
	lab := newSyncLab(t, "o", "feat/x")
	if got := lab.sync(); got.stdout != "feat/x has all of main already\n" {
		t.Errorf("up to date: got %d %q %q", got.code, got.stdout, got.stderr)
	}
	lab.onMain(map[string]string{"m.txt": "m\n"})

	got := lab.sync("--rebase")

	if restore := "it was at " + lab.start; got.code != output.OK || !strings.Contains(got.stdout, restore) || !strings.Contains(got.stdout, "not pushed") {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
	lab.onMain(map[string]string{"a.txt": theirs})
	stop := lab.sync("--rebase")
	if stop.code != output.Conflict || !strings.Contains(stop.stderr, "a.txt") || !strings.Contains(stop.stderr, "git rebase --abort") {
		t.Errorf("got %d %q", stop.code, stop.stderr)
	}
}
