package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/config"
)

// files writes the user's config.yml and the repository's .ghm.yml, skipping
// an empty one, and returns the repository root.
func files(t *testing.T, user, repo string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	root := filepath.Join(home, "repo")
	for path, content := range map[string]string{filepath.Join(home, "xdg", "ghm", "config.yml"): user, filepath.Join(root, ".ghm.yml"): repo} {
		if content == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLoadWithoutSettingsGivesDefaults(t *testing.T) {
	for name, user := range map[string]string{"no files": "", "only a comment": "# nothing yet\n"} {
		t.Run(name, func(t *testing.T) {
			root := files(t, user, "")

			got, err := config.Load(root)

			if err != nil || !reflect.DeepEqual(got, config.Config{PR: config.PR{Sync: "merge"}}) {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
}

func TestRepositoryFileOverridesUserFileKeyByKey(t *testing.T) {
	root := files(t,
		"pr:\n  template: user.md\n  reviewers: [alice, org/team]\n  labels: [a]\nreview_bots:\n  copilot: [Copilot]\n  other: [bot1]\n",
		"pr:\n  reviewers: []\n  sync: rebase\nreview_bots:\n  other: [bot2, bot3]\n")

	got, err := config.Load(root)

	want := config.Config{
		PR:         config.PR{Template: "user.md", Reviewers: []string{}, Labels: []string{"a"}, Sync: "rebase"},
		ReviewBots: map[string][]string{"copilot": {"Copilot"}, "other": {"bot2", "bot3"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}
}

func TestLoadWithoutARepositoryReadsOnlyTheUserFile(t *testing.T) {
	files(t, "pr:\n  labels: [a]\n", "")

	got, err := config.Load("")

	if err != nil || !reflect.DeepEqual(got.PR.Labels, []string{"a"}) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestInvalidFileNamesItsPath(t *testing.T) {
	tests := []struct{ name, user, repo, wantFile string }{
		{"unknown key", "pr:\n  title: x\n", "", "config.yml"},
		{"unknown top-level key", "", "host: github.example.com\n", ".ghm.yml"},
		{"bad sync", "", "pr:\n  sync: squash\n", ".ghm.yml"},
		{"wrong type", "pr:\n  reviewers: alice\n", "", "config.yml"},
		{"not YAML", "pr: [\n", "", "config.yml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := files(t, tt.user, tt.repo)

			_, err := config.Load(root)

			if !errors.Is(err, config.ErrInvalid) || !strings.Contains(err.Error(), tt.wantFile) {
				t.Errorf("got %v, want ErrInvalid naming %s", err, tt.wantFile)
			}
		})
	}
}

func TestUserPathFallsBackToDotConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")

	got, err := config.UserPath()

	if want := filepath.Join(home, ".config", "ghm", "config.yml"); err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}
