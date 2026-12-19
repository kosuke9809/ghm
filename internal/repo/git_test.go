package repo_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kosuke9809/ghm/internal/repo"
)

func gitRepo(t *testing.T, cmds ...[]string) {
	t.Helper()
	dir := t.TempDir()
	config := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(config, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	for _, args := range append([][]string{{"init", "-q"}}, cmds...) {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func TestBaseReadsRemotesFromGit(t *testing.T) {
	gitRepo(t,
		[]string{"remote", "add", "origin", "https://alice@github.com/me/r.git"},
		[]string{"remote", "add", "upstream", "git@github.com:up/r.git"},
		[]string{"remote", "set-url", "--push", "upstream", "git@github.com:nobody/else.git"},
		[]string{"remote", "add", "local", "../elsewhere"},
	)

	_, err := repo.Base(t.Context(), "")

	var amb *repo.AmbiguousError
	if !errors.As(err, &amb) {
		t.Fatalf("err = %v, want *AmbiguousError", err)
	}
	want := []repo.Remote{
		{Name: "upstream", Host: "github.com", Owner: "up", Repo: "r"},
		{Name: "origin", Host: "github.com", Owner: "me", Repo: "r", Username: "alice"},
	}
	if !reflect.DeepEqual(amb.Candidates, want) {
		t.Errorf("candidates = %+v, want %+v", amb.Candidates, want)
	}
}

func TestBaseUsesConfiguredRepo(t *testing.T) {
	gitRepo(t,
		[]string{"remote", "add", "origin", "https://github.com/me/r.git"},
		[]string{"remote", "add", "upstream", "https://github.com/up/r.git"},
		[]string{"config", "ghm.base-repo", "up/r"},
	)

	got, err := repo.Base(t.Context(), "")

	if err != nil {
		t.Fatal(err)
	}
	if want := (repo.Repo{Host: "github.com", Owner: "up", Name: "r"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestBaseFlagWorksOutsideGitRepository(t *testing.T) {
	t.Chdir(t.TempDir())

	got, err := repo.Base(t.Context(), "o/r")

	if err != nil {
		t.Fatal(err)
	}
	if want := (repo.Repo{Host: "github.com", Owner: "o", Name: "r"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestOutsideGitRepositoryReportsNotGitRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(mustGetwd(t)))

	_, baseErr := repo.Base(t.Context(), "")
	_, viewErr := repo.ConfiguredBase(t.Context())
	setErr := repo.SetConfiguredBase(t.Context(), repo.Repo{Host: "github.com", Owner: "o", Name: "r"})
	_, branchErr := repo.CurrentBranch(t.Context())

	for name, err := range map[string]error{"Base": baseErr, "ConfiguredBase": viewErr, "SetConfiguredBase": setErr, "CurrentBranch": branchErr} {
		if !errors.Is(err, repo.ErrNotGitRepository) {
			t.Errorf("%s: got %v, want ErrNotGitRepository", name, err)
		}
	}
}

func TestCurrentBranch(t *testing.T) {
	gitRepo(t, []string{"checkout", "-q", "-b", "feat/x"})

	got, err := repo.CurrentBranch(t.Context())

	if got != "feat/x" || err != nil {
		t.Errorf("got %q, %v, want feat/x", got, err)
	}
}

func TestCurrentBranchOnDetachedHead(t *testing.T) {
	gitRepo(t,
		[]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
		[]string{"checkout", "-q", "--detach"},
	)

	_, err := repo.CurrentBranch(t.Context())

	if !errors.Is(err, repo.ErrDetachedHead) {
		t.Errorf("err = %v, want ErrDetachedHead", err)
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

func TestPushTarget(t *testing.T) {
	tests := []struct {
		name               string
		config             [][]string
		wantRemote, wantAs string
	}{
		{"no upstream", nil, "", "feat"},
		{"upstream", [][]string{{"branch.feat.remote", "origin"}, {"branch.feat.merge", "refs/heads/feature"}}, "origin", "feature"},
		{"local upstream", [][]string{{"branch.feat.remote", "."}, {"branch.feat.merge", "refs/heads/main"}}, "", "feat"},
		{"push default", [][]string{{"branch.feat.remote", "upstream"}, {"branch.feat.merge", "refs/heads/main"}, {"remote.pushDefault", "fork"}}, "fork", "feat"},
		{"push remote", [][]string{{"remote.pushDefault", "fork"}, {"branch.feat.pushRemote", "mine"}}, "mine", "feat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cmds [][]string
			for _, kv := range tt.config {
				cmds = append(cmds, []string{"config", kv[0], kv[1]})
			}
			gitRepo(t, cmds...)

			remote, as, err := repo.PushTarget(t.Context(), "feat")

			if err != nil || remote != tt.wantRemote || as != tt.wantAs {
				t.Errorf("got %q %q %v, want %q %q", remote, as, err, tt.wantRemote, tt.wantAs)
			}
		})
	}
}

func commit(message string) []string {
	return []string{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", message}
}

func TestCommitsListsTheHeadsOwnNewestFirst(t *testing.T) {
	gitRepo(t,
		commit("base"),
		[]string{"branch", "trunk"},
		[]string{"checkout", "-q", "-b", "feat"},
		commit("first\n\nwhy it\nmatters\n"),
		commit("second"),
		[]string{"checkout", "-q", "trunk"},
		commit("on trunk"),
	)

	got, err := repo.Commits(t.Context(), "trunk", "feat")

	want := []repo.Commit{{Title: "second"}, {Title: "first", Body: "why it\nmatters"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
}

func TestRevAndIsAncestor(t *testing.T) {
	gitRepo(t, commit("one"), []string{"tag", "one"}, commit("two"))
	ctx := t.Context()

	one, err1 := repo.Rev(ctx, "one")
	two, err2 := repo.Rev(ctx, "HEAD")
	_, missing := repo.Rev(ctx, "nope")

	if err1 != nil || err2 != nil || len(one) != 40 || one == two || missing == nil {
		t.Fatalf("one %q %v, two %q %v, missing %v", one, err1, two, err2, missing)
	}
	if !repo.IsAncestor(ctx, one, two) || !repo.IsAncestor(ctx, two, two) || repo.IsAncestor(ctx, two, one) {
		t.Error("ancestry is wrong")
	}
	if repo.IsAncestor(ctx, one, "0123456789012345678901234567890123456789") {
		t.Error("an unknown commit has ancestors")
	}
}

func TestRootIsTheTopDirectory(t *testing.T) {
	gitRepo(t)
	top, _ := os.Getwd()
	if err := os.Mkdir("sub", 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")

	got, err := repo.Root(t.Context())

	if want, _ := filepath.EvalSymlinks(top); err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}
