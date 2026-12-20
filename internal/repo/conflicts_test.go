package repo_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/repo"
)

// conflicting makes a repository whose branches left and right both change
// "a b.txt" and "é.txt", and each a file of its own.
func conflicting(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"base", "left", "right"} {
		if name == "base" {
			gitIn(t, "init", "-q", "-b", "base")
		} else {
			gitIn(t, "switch", "-q", "-c", name, "base")
		}
		for _, file := range []string{"a b.txt", "é.txt", name + ".txt"} {
			if err := os.WriteFile(file, []byte(name+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		gitIn(t, "add", "-A")
		gitIn(t, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", name)
	}
	return dir
}

func gitIn(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// contents is every file under dir.
func contents(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestConflictsListsTheFilesAndChangesNothing(t *testing.T) {
	dir := conflicting(t)
	before := contents(t, dir)

	files, ok := repo.Conflicts(t.Context(), gitIn(t, "rev-parse", "left"), gitIn(t, "rev-parse", "right"))

	if want := []string{"a b.txt", "é.txt"}; !ok || !reflect.DeepEqual(files, want) {
		t.Errorf("got %q, %t, want %q", files, ok, want)
	}
	if !reflect.DeepEqual(contents(t, dir), before) {
		t.Error("the repository changed")
	}
}

func TestConflictsOfACleanMergeIsEmpty(t *testing.T) {
	conflicting(t)

	if files, ok := repo.Conflicts(t.Context(), "base", "left"); !ok || len(files) != 0 {
		t.Errorf("got %q, %t, want none", files, ok)
	}
}

func TestConflictsIsUnknownWithoutTheCommits(t *testing.T) {
	conflicting(t)
	missing := strings.Repeat("1", 40)

	if files, ok := repo.Conflicts(t.Context(), missing, "left"); ok {
		t.Errorf("missing commit: got %q", files)
	}
	t.Chdir(t.TempDir())
	if files, ok := repo.Conflicts(t.Context(), missing, missing); ok {
		t.Errorf("no repository: got %q", files)
	}
}

func TestConflictsDoesNotFetchWhatAPartialCloneLacks(t *testing.T) {
	source := conflicting(t)
	gitIn(t, "config", "uploadpack.allowFilter", "true")
	gitIn(t, "config", "uploadpack.allowAnySHA1InWant", "true")
	left, right := gitIn(t, "rev-parse", "left"), gitIn(t, "rev-parse", "right")
	clone := filepath.Join(t.TempDir(), "clone")
	gitIn(t, "clone", "-q", "--filter=blob:none", "--no-checkout", "file://"+source, clone)
	t.Chdir(clone)
	before := contents(t, clone)

	files, ok := repo.Conflicts(t.Context(), left, right)

	if ok {
		t.Errorf("got %q without the files' contents", files)
	}
	if !reflect.DeepEqual(contents(t, clone), before) {
		t.Error("git fetched into the clone")
	}
	// Plain merge-tree does fetch them, so this clone can show the difference.
	_ = exec.Command("git", "merge-tree", "--write-tree", left, right).Run()
	if reflect.DeepEqual(contents(t, clone), before) {
		t.Error("merge-tree had nothing to fetch")
	}
}
