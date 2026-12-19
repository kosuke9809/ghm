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
