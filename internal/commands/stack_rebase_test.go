package commands_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// restackLab has the local stack main ← a ← b ← c, made with stack init and
// stack add, with a commit of each branch's own, a.txt and so on, all pushed.
// It is on c.
func restackLab(t *testing.T, routes map[string]route) *stackLab {
	t.Helper()
	l := newStackLab(t, routes)
	l.ok("init", "a")
	commitFile(t, "a.txt", "a")
	l.ok("add", "b")
	commitFile(t, "b.txt", "b")
	l.ok("add", "c")
	commitFile(t, "c.txt", "c")
	gitOut(t, "push", "-q", "origin", "a", "b", "c")
	return l
}

// commitFile commits file with content in the clone, and returns the commit.
func commitFile(t *testing.T, file, content string) string {
	t.Helper()
	writeFile(t, file, content+"\n")
	gitOut(t, "add", file)
	gitOut(t, "commit", "-q", "-m", file+" "+content)
	return gitOut(t, "rev-parse", "HEAD")
}

// onMain commits file with content on main on GitHub, and returns the commit.
func (l *stackLab) onMain(file, content string) string {
	l.t.Helper()
	gitOut(l.t, "-C", l.seed(), "switch", "-q", "main")
	writeFile(l.t, filepath.Join(l.seed(), file), content+"\n")
	gitOut(l.t, "-C", l.seed(), "add", file)
	gitOut(l.t, "-C", l.seed(), "commit", "-q", "-m", "on main: "+file+" "+content)
	l.push("main")
	return gitOut(l.t, "-C", l.seed(), "rev-parse", "HEAD")
}

// onGitHub is the commit of branch on GitHub.
func (l *stackLab) onGitHub(branch string) string {
	l.t.Helper()
	return gitOut(l.t, "-C", filepath.Join(l.root, "o", "r.git"), "rev-parse", "--verify", "-q", "refs/heads/"+branch)
}

// branchTips are the commits of the branches here.
func branchTips(t *testing.T, names ...string) string {
	t.Helper()
	var tips []string
	for _, name := range names {
		tips = append(tips, name+"="+gitOut(t, "rev-parse", "--verify", "-q", "refs/heads/"+name))
	}
	return strings.Join(tips, " ")
}

// assertStacked fails unless each of branches has the one before it, the
// first trunk, and one commit of its own.
func assertStacked(t *testing.T, trunk string, branches ...string) {
	t.Helper()
	below := trunk
	for _, b := range branches {
		if !isAncestor(below, b) {
			t.Errorf("%s is not on %s", b, below)
		} else if n := gitOut(t, "rev-list", "--count", below+".."+b); n != "1" {
			t.Errorf("%s has %s commits of its own on %s, want 1:\n%s", b, n, below, gitOut(t, "log", "--oneline", below+".."+b))
		}
		below = b
	}
}

func TestStackRebasePutsEachBranchOnTheOneBelow(t *testing.T) {
	l := restackLab(t, nil)
	gitOut(t, "switch", "-q", "a")
	writeFile(t, "a.txt", "a, amended\n")
	gitOut(t, "commit", "-q", "-a", "--amend", "-m", "a amended")
	gitOut(t, "switch", "-q", "b")
	trunk := l.onMain("m.txt", "m")

	got := l.ok("rebase")

	if fmt.Sprint(got["rebased"]) != "[a b c]" || got["branch"] != "b" || currentBranchOf(t) != "b" {
		t.Errorf("got %v on %s, want a, b and c rebased, and on b", got, currentBranchOf(t))
	}
	assertStacked(t, trunk, "a", "b", "c")
	if rev(t, "refs/heads/main") != trunk {
		t.Errorf("main stayed at %s, want it moved on to %s", rev(t, "refs/heads/main"), trunk)
	}
	s := l.stacks()[0]
	if s.Branches[0].Base != trunk || s.Branches[1].Base != rev(t, "a") || s.Branches[2].Base != rev(t, "b") {
		t.Errorf("bases %+v, want each the branch below", s.Branches)
	}
	before := branchTips(t, "a", "b", "c")
	if again := l.ok("rebase"); fmt.Sprint(again["rebased"]) != "[]" || branchTips(t, "a", "b", "c") != before {
		t.Errorf("again: %v, want nothing moved", again)
	}
}

// A base recorded before the branch had commits is older than where the
// branch forked; the reflog of the branch below knows better.
func TestStackRebaseLeavesTheOldCommitsOfAnAmendedBranchBehind(t *testing.T) {
	l := newStackLab(t, nil)
	l.ok("init", "a", "b")
	gitOut(t, "switch", "-q", "a")
	commitFile(t, "a.txt", "a")
	gitOut(t, "switch", "-q", "b")
	gitOut(t, "reset", "-q", "--hard", "a")
	commitFile(t, "b.txt", "b")
	gitOut(t, "switch", "-q", "a")
	writeFile(t, "a.txt", "a, amended\n")
	gitOut(t, "commit", "-q", "-a", "--amend", "-m", "a amended")

	if got := l.ok("rebase"); fmt.Sprint(got["rebased"]) != "[b]" {
		t.Errorf("got %v, want b rebased", got)
	}
	assertStacked(t, "main", "a", "b")
}

func TestStackRebaseDropsTheCommitsOfAMergedBranch(t *testing.T) {
	l := newStackLab(t, map[string]route{"POST /graphql": stackGraphQL(map[string][]string{"a": {stackPRNode(11, "a", "MERGED")}}, nil)})
	l.ok("init", "a")
	commitFile(t, "a.txt", "1")
	commitFile(t, "a.txt", "2")
	l.ok("add", "b")
	commitFile(t, "b.txt", "b")
	l.ok("add", "c")
	commitFile(t, "c.txt", "c")
	// a was squash-merged, so main has its change in another commit.
	trunk := l.onMain("a.txt", "2")

	got := l.ok("rebase")

	if fmt.Sprint(got["rebased"]) != "[b c]" {
		t.Errorf("got %v, want b and c rebased", got)
	}
	assertStacked(t, trunk, "b", "c")
	if s := l.stacks()[0]; !s.Branches[0].Merged || s.Branches[1].Base != trunk {
		t.Errorf("stack %+v, want a merged and b on %s", s, trunk)
	}
}

func TestStackRebaseStopsAtAConflict(t *testing.T) {
	l := restackLab(t, nil)
	trunk := l.onMain("b.txt", "main's")
	before := branchTips(t, "a", "b", "c")

	got := l.run("rebase", "--json")

	e := jsonError(t, got.stderr)
	if got.code != output.Conflict || e["kind"] != "conflict" || e["branch"] != "b" || fmt.Sprint(e["files"]) != "[b.txt]" ||
		!strings.Contains(fmt.Sprint(e["hint"]), "ghm stack rebase --continue") {
		t.Fatalf("got %d %v, want a conflict in b.txt of b", got.code, e)
	}
	if branchTips(t, "a", "b", "c") != before {
		t.Errorf("a branch moved before the rebase was done")
	}
	l.refused(output.Unmet, "operation_in_progress", "rebase")

	if aborted := l.ok("rebase", "--abort"); aborted["branch"] != "c" || currentBranchOf(t) != "c" || branchTips(t, "a", "b", "c") != before {
		t.Errorf("abort: %v on %s, want every branch back, and on c", aborted, currentBranchOf(t))
	}

	l.run("rebase")
	writeFile(t, "b.txt", "both\n")
	gitOut(t, "add", "b.txt")
	done := l.ok("rebase", "--continue")

	if fmt.Sprint(done["rebased"]) != "[a b c]" || currentBranchOf(t) != "c" {
		t.Errorf("continue: %v on %s, want a, b and c rebased, and on c", done, currentBranchOf(t))
	}
	assertStacked(t, trunk, "a")
	if !isAncestor("a", "b") || !isAncestor("b", "c") || gitOut(t, "show", "c:b.txt") != "both" {
		t.Errorf("b and c are not on a, with b.txt as resolved")
	}
	if s := l.stacks()[0]; s.Branches[2].Base != rev(t, "b") {
		t.Errorf("c's base is %s, want b", s.Branches[2].Base)
	}
	l.refused(output.Unmet, "no_rebase", "rebase", "--continue")
}

func TestStackRebaseRefuses(t *testing.T) {
	l := restackLab(t, nil)
	l.onMain("m.txt", "m")

	writeFile(t, "c.txt", "changed\n")
	l.refused(output.Unmet, "uncommitted_changes", "rebase")
	gitOut(t, "checkout", "c.txt")

	dir := filepath.Join(t.TempDir(), "wt")
	gitOut(t, "worktree", "add", "-q", dir, "b")
	l.refused(output.Unmet, "checked_out_elsewhere", "rebase")
	gitOut(t, "worktree", "remove", dir)

	gitOut(t, "switch", "-q", "-c", "x")
	l.refused(output.NotFound, "not_in_stack", "rebase")
	l.refused(output.Unmet, "no_rebase", "rebase", "--abort")
}

func TestStackRebaseUpstackAndDownstack(t *testing.T) {
	l := restackLab(t, nil)
	trunk := l.onMain("m.txt", "m")
	gitOut(t, "switch", "-q", "b")
	oldC := rev(t, "c")

	if got := l.ok("rebase", "--downstack"); fmt.Sprint(got["rebased"]) != "[a b]" || rev(t, "c") != oldC {
		t.Errorf("--downstack: %v, c at %s; want a and b rebased, and c left", got, rev(t, "c"))
	}
	assertStacked(t, trunk, "a", "b")

	if got := l.ok("rebase", "--upstack"); fmt.Sprint(got["rebased"]) != "[c]" {
		t.Errorf("--upstack: %v, want c rebased", got)
	}
	assertStacked(t, trunk, "a", "b", "c")
}

func TestStackRebaseNoTrunkFetchesNothing(t *testing.T) {
	l := restackLab(t, nil)
	l.onMain("m.txt", "m")
	gitOut(t, "switch", "-q", "a")
	writeFile(t, "a.txt", "a, amended\n")
	gitOut(t, "commit", "-q", "-a", "--amend", "-m", "a amended")
	tracking := rev(t, "refs/remotes/origin/main")

	if got := l.ok("rebase", "--no-trunk"); fmt.Sprint(got["rebased"]) != "[b c]" {
		t.Errorf("got %v, want b and c rebased", got)
	}
	assertStacked(t, l.base, "a", "b", "c")
	if rev(t, "refs/remotes/origin/main") != tracking {
		t.Error("--no-trunk fetched")
	}
}

func TestStackRebaseDryRunChangesNothing(t *testing.T) {
	l := restackLab(t, nil)
	l.onMain("m.txt", "m")
	gitOut(t, "fetch", "-q", "origin")
	before := l.state()

	got := l.run("rebase", "--dry-run")

	if got.code != output.OK || l.state() != before {
		t.Fatalf("got %d, changed: %v\n%s", got.code, l.state() != before, got.stderr)
	}
	for _, want := range []string{"git fetch --quiet --no-tags origin", "git rebase --interactive --onto main", "update-ref refs/heads/b"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, got.stdout)
		}
	}
}

func TestStackSyncRebasesAndPushes(t *testing.T) {
	l := restackLab(t, nil)
	trunk := l.onMain("m.txt", "m")
	gitOut(t, "fetch", "-q", "origin")
	before := l.state()
	plan := l.run("sync", "--dry-run")
	if plan.code != output.OK || l.state() != before {
		t.Fatalf("--dry-run: got %d, changed: %v\n%s", plan.code, l.state() != before, plan.stderr)
	}
	for _, want := range []string{"git rebase --interactive --onto main", "git push --quiet --atomic", "refs/heads/c:refs/heads/c"} {
		if !strings.Contains(plan.stdout, want) {
			t.Errorf("--dry-run plan lacks %q:\n%s", want, plan.stdout)
		}
	}

	got := l.ok("sync")

	if fmt.Sprint(got["rebased"]) != "[a b c]" || fmt.Sprint(got["pushed"]) != "[a b c]" || got["unstacked"] != false {
		t.Errorf("got %v, want a, b and c rebased and pushed", got)
	}
	assertStacked(t, trunk, "a", "b", "c")
	for _, b := range []string{"a", "b", "c"} {
		if l.onGitHub(b) != rev(t, b) {
			t.Errorf("%s is %s on GitHub, want %s", b, l.onGitHub(b), rev(t, b))
		}
	}
	if again := l.ok("sync"); fmt.Sprint(again["rebased"]) != "[]" || fmt.Sprint(again["pushed"]) != "[]" {
		t.Errorf("again: %v, want nothing to do", again)
	}
	pushed := fmt.Sprintf("a@%s b@%s c@%s", rev(t, "a"), rev(t, "b"), rev(t, "c"))
	if log := auditLog(t); len(log) != 1 || log[0]["repo"] != "o/r" || log[0]["target"] != pushed {
		t.Errorf("audit log %v, want one line for the push of %s", log, pushed)
	}
}

func TestStackSyncPutsEveryBranchBackOnAConflict(t *testing.T) {
	l := restackLab(t, nil)
	l.onMain("b.txt", "main's")
	before := branchTips(t, "a", "b", "c")

	got := l.run("sync", "--json")

	e := jsonError(t, got.stderr)
	want := "rebasing b stopped at conflicts in b.txt; every branch of the stack is back as it was, and nothing was pushed"
	if got.code != output.Conflict || e["kind"] != "conflict" || e["message"] != want ||
		!strings.Contains(fmt.Sprint(e["hint"]), "ghm stack rebase") {
		t.Fatalf("got %d %v, want a conflict that points to stack rebase", got.code, e)
	}
	if branchTips(t, "a", "b", "c") != before || currentBranchOf(t) != "c" || l.onGitHub("b") != rev(t, "b") {
		t.Errorf("not every branch is back, on c, and unpushed")
	}
	l.ok("rebase", "--no-trunk")
}

func TestStackSyncTakesWhatTheRemoteHas(t *testing.T) {
	l := restackLab(t, nil)
	gitOut(t, "switch", "-q", "-c", "other", "b")
	commitFile(t, "b2.txt", "theirs")
	gitOut(t, "push", "-q", "origin", "other:b")
	gitOut(t, "switch", "-q", "c")
	gitOut(t, "branch", "-q", "-D", "other")

	got := l.ok("sync")

	if fmt.Sprint(got["pulled"]) != "[b]" || fmt.Sprint(got["rebased"]) != "[c]" || fmt.Sprint(got["pushed"]) != "[c]" {
		t.Errorf("got %v, want b taken, and c rebased and pushed", got)
	}
	if rev(t, "b") != l.onGitHub("b") || !isAncestor("b", "c") {
		t.Errorf("b is not GitHub's, or c not on it")
	}
}

func TestStackSyncNeverOverwritesChangesOfTheRemote(t *testing.T) {
	l := restackLab(t, nil)
	gitOut(t, "switch", "-q", "-c", "other", "b")
	commitFile(t, "b2.txt", "theirs")
	gitOut(t, "push", "-q", "origin", "other:b")
	gitOut(t, "switch", "-q", "b")
	gitOut(t, "branch", "-q", "-D", "other")
	writeFile(t, "b.txt", "b, amended\n")
	gitOut(t, "commit", "-q", "-a", "--amend", "-m", "b amended")
	gitOut(t, "switch", "-q", "c")

	l.refused(output.Unmet, "branch_diverged", "sync")
}

// After GitHub merges the bottom of a stack, it rebases the branches above
// onto the trunk itself.
func TestStackSyncTakesTheBranchesThatGitHubRebased(t *testing.T) {
	l := restackLab(t, map[string]route{"POST /graphql": stackGraphQL(map[string][]string{"a": {stackPRNode(11, "a", "MERGED")}}, nil)})
	trunk := l.onMain("a.txt", "a")
	gitOut(t, "fetch", "-q", "origin")
	gitOut(t, "switch", "-q", "-c", "other", trunk)
	gitOut(t, "cherry-pick", "b", "c")
	gitOut(t, "push", "-q", "-f", "origin", "other~1:b", "other:c")
	gitOut(t, "switch", "-q", "c")
	gitOut(t, "branch", "-q", "-D", "other")

	got := l.ok("sync")

	if fmt.Sprint(got["pulled"]) != "[b c]" || fmt.Sprint(got["rebased"]) != "[]" || fmt.Sprint(got["pushed"]) != "[]" {
		t.Errorf("got %v, want b and c taken from GitHub, and nothing pushed", got)
	}
	if rev(t, "b") != l.onGitHub("b") || rev(t, "c") != l.onGitHub("c") {
		t.Errorf("b and c are not GitHub's")
	}
}

// --dry-run fetches nothing, so it cannot tell whether a branch that the
// remote moved since takes the remote's commits; it plans no push of it.
func TestStackSyncDryRunPushesNoBranchThatItHasNotFetched(t *testing.T) {
	l := restackLab(t, nil)
	gitOut(t, "-C", l.seed(), "fetch", "-q", filepath.Join(l.root, "o", "r.git"), "+b:b")
	l.commit("b", "b2.txt")
	l.push("b")

	got := l.run("sync", "--dry-run")

	if got.code != output.OK || strings.Contains(got.stdout, "git push") || !strings.Contains(got.stderr, "commits of b that are not fetched") {
		t.Errorf("got %d, want no push of b, and a warning:\n%s\n%s", got.code, got.stdout, got.stderr)
	}
}

func TestStackSyncPrunesMergedBranches(t *testing.T) {
	l := restackLab(t, map[string]route{"POST /graphql": stackGraphQL(map[string][]string{"a": {stackPRNode(11, "a", "MERGED")}}, nil)})
	l.onMain("a.txt", "a")
	gitOut(t, "switch", "-q", "a")

	got := l.ok("sync", "--prune")

	if fmt.Sprint(got["pruned"]) != "[a]" || got["branch"] != "b" || currentBranchOf(t) != "b" {
		t.Errorf("got %v on %s, want a deleted, and on b", got, currentBranchOf(t))
	}
	if gitOut(t, "branch", "--list", "a") != "" || l.stacks()[0].String() != "main ← a ← b ← c" {
		t.Errorf("a is still here, or the stack lost it: %v", l.stacks())
	}
}

// githubStackLab is restackLab as stack #20 on GitHub, whose pull requests
// are those of heads, numbered from 11.
func githubStackLab(t *testing.T, base string, heads []string, routes map[string]route) *stackLab {
	t.Helper()
	var prs []stackEntry
	for i, head := range heads {
		prs = append(prs, stackEntry{number: 11 + i, branch: head})
	}
	if routes == nil {
		routes = map[string]route{}
	}
	routes["GET /repos/o/r/stacks/20"] = reply(200, stackJSON(20, base, prs...))
	l := restackLab(t, routes)
	s := l.stacks()[0]
	s.Number = 20
	l.writeStacks(s)
	return l
}

// pushNew puts a new branch on GitHub, with a commit on top of from.
func pushNew(t *testing.T, name, from string) {
	t.Helper()
	gitOut(t, "switch", "-q", "-c", name, from)
	commitFile(t, name+".txt", name)
	gitOut(t, "push", "-q", "origin", name)
	gitOut(t, "switch", "-q", "c")
	gitOut(t, "branch", "-q", "-D", name)
}

func TestStackSyncTakesWhatGitHubHasOnTop(t *testing.T) {
	l := githubStackLab(t, "main", []string{"a", "b", "c", "d"}, nil)
	pushNew(t, "d", "c")

	got := l.ok("sync")

	if fmt.Sprint(got["pulled"]) != "[d]" || l.stacks()[0].String() != "main ← a ← b ← c ← d" || rev(t, "d") != l.onGitHub("d") {
		t.Errorf("got %v, stacks %v; want d taken in from GitHub", got, l.stacks())
	}
}

func TestStackSyncWithADivergedStack(t *testing.T) {
	heads := []string{"a", "x"}
	t.Run("without a terminal", func(t *testing.T) {
		l := githubStackLab(t, "main", heads, nil)

		e := l.refused(output.Unmet, "stack_diverged", "sync")

		if fmt.Sprint(e["local"]) != "[a b c]" || fmt.Sprint(e["remote"]) != "[a x]" {
			t.Errorf("got %v", e)
		}
	})
	t.Run("prefer remote", func(t *testing.T) {
		l := githubStackLab(t, "main", heads, nil)
		pushNew(t, "x", "a")

		got := l.ok("sync", "--prefer", "remote")

		if s := l.stacks()[0]; s.String() != "main ← a ← x" || s.Number != 20 || fmt.Sprint(got["pulled"]) != "[x]" {
			t.Errorf("got %v, stacks %v; want GitHub's stack", got, l.stacks())
		}
	})
	t.Run("prefer local", func(t *testing.T) {
		calls := 0
		l := githubStackLab(t, "main", heads, map[string]route{"POST /repos/o/r/stacks/20/unstack": func(restCall) (int, string) {
			if calls++; calls == 1 {
				return 409, `{"message":"another change to the stack is going on"}`
			}
			return 200, stackJSON(20, "main")
		}})
		before := branchTips(t, "a", "b", "c")

		got := l.ok("sync", "--prefer", "local")

		if got["unstacked"] != true || got["branch"] != currentBranchOf(t) || calls != 2 || branchTips(t, "a", "b", "c") != before ||
			l.onGitHub("b") != rev(t, "b") {
			t.Errorf("got %v after %d calls; want unstacked on the second, and no branch changed or pushed", got, calls)
		}
		if s := l.stacks()[0]; s.Number != 0 || s.String() != "main ← a ← b ← c" {
			t.Errorf("stacks %+v, want the local stack without a number", s)
		}
	})
}

func TestStackSyncFollowsABaseChange(t *testing.T) {
	l := githubStackLab(t, "dev", []string{"a", "b", "c"}, nil)
	gitOut(t, "-C", l.seed(), "switch", "-q", "-c", "dev", l.base)
	dev := l.commit("dev", "d")
	l.push("dev")
	l.onMain("m.txt", "m")
	gitOut(t, "fetch", "-q", "origin")

	l.refused(output.Unmet, "base_changed", "sync")
	got := l.ok("sync", "--accept-base-change")

	if fmt.Sprint(got["rebased"]) != "[a b c]" || l.stacks()[0].Trunk != "dev" || l.onGitHub("a") != rev(t, "a") {
		t.Errorf("got %v, stacks %v; want the stack rebased onto dev and pushed", got, l.stacks())
	}
	assertStacked(t, dev, "a", "b", "c")
}
