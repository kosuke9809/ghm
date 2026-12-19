package commands_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/output"
)

func recordedBase(t *testing.T) string {
	t.Helper()
	out, _ := exec.Command("git", "config", "--local", "--get", "ghm.base-repo").Output()
	return strings.TrimSpace(string(out))
}

func TestSetDefaultRecordsAnExistingRepo(t *testing.T) {
	for name, args := range map[string][]string{
		"argument": {"repo", "set-default", "up/r"},
		"-R":       {"-R", "up/r", "repo", "set-default"},
	} {
		t.Run(name, func(t *testing.T) {
			gitRepo(t, authtest.Helper(secret))

			got := run(t, opts{api: fakeGitHub(t, "up/r")}, args...)

			if got.code != output.OK || recordedBase(t) != "up/r" {
				t.Errorf("got %d, recorded %q, stderr %q", got.code, recordedBase(t), got.stderr)
			}
			assertNoSecret(t, got)
		})
	}
}

func TestSetDefaultRefusesAMissingRepo(t *testing.T) {
	gitRepo(t, authtest.Helper(secret))

	got := run(t, opts{api: fakeGitHub(t, "up/r")}, "repo", "set-default", "nope/r")

	if got.code != output.NotFound || recordedBase(t) != "" {
		t.Errorf("got %d, recorded %q, want 5 and nothing recorded", got.code, recordedBase(t))
	}
	assertNoSecret(t, got)
}

func TestSetDefaultDryRunWritesNothing(t *testing.T) {
	gitRepo(t, authtest.Helper(secret), []string{"config", "ghm.base-repo", "old/r"})
	api := fakeGitHub(t, "up/r")

	set := run(t, opts{api: api}, "repo", "set-default", "up/r", "--dry-run")
	unset := run(t, opts{api: api}, "repo", "set-default", "--unset", "--dry-run")

	if set.code != output.OK || !strings.Contains(set.stdout, "up/r") {
		t.Errorf("set: got %d %q", set.code, set.stdout)
	}
	if unset.code != output.OK || unset.stdout == "" {
		t.Errorf("unset: got %d %q", unset.code, unset.stdout)
	}
	if got := recordedBase(t); got != "old/r" {
		t.Errorf("recorded %q, want old/r untouched", got)
	}
}

func TestSetDefaultView(t *testing.T) {
	gitRepo(t, "")

	unset := run(t, opts{}, "repo", "set-default", "--view")
	if err := exec.Command("git", "config", "ghm.base-repo", "up/r").Run(); err != nil {
		t.Fatal(err)
	}
	set := run(t, opts{}, "repo", "set-default", "--view")

	if unset.code != output.OK || unset.stdout != "" || !strings.Contains(unset.stderr, "ghm repo set-default owner/repo") {
		t.Errorf("unset: got %d, stdout %q, stderr %q", unset.code, unset.stdout, unset.stderr)
	}
	if set.code != output.OK || set.stdout != "up/r\n" {
		t.Errorf("set: got %d %q", set.code, set.stdout)
	}
}

func TestSetDefaultUnsetIsIdempotent(t *testing.T) {
	gitRepo(t, "", []string{"config", "ghm.base-repo", "up/r"})

	first := run(t, opts{}, "repo", "set-default", "--unset")
	second := run(t, opts{}, "repo", "set-default", "--unset")

	if first.code != output.OK || second.code != output.OK || recordedBase(t) != "" {
		t.Errorf("got %d then %d, recorded %q", first.code, second.code, recordedBase(t))
	}
}

func TestSetDefaultChoosesAmongRemotesOnATerminal(t *testing.T) {
	gitRepo(t, "",
		[]string{"remote", "add", "origin", "https://github.com/me/r.git"},
		[]string{"remote", "add", "upstream", "git@github.com:up/r.git"},
	)

	got := run(t, opts{interactive: true, stdin: "2\n"}, "repo", "set-default")

	if got.code != output.OK || recordedBase(t) != "me/r" {
		t.Errorf("got %d, recorded %q, stderr %q", got.code, recordedBase(t), got.stderr)
	}
	if !strings.Contains(got.stderr, "1. up/r (upstream)") || !strings.Contains(got.stderr, "2. me/r (origin)") {
		t.Errorf("stderr = %q, want the remotes numbered upstream first", got.stderr)
	}
}

func TestSetDefaultUsageErrors(t *testing.T) {
	tests := map[string]opts{
		"no repository without a terminal": {},
		"invalid choice":                   {interactive: true, stdin: "9\n"},
	}
	for name, o := range tests {
		t.Run(name, func(t *testing.T) {
			gitRepo(t, "", []string{"remote", "add", "origin", "https://github.com/me/r.git"})

			got := run(t, o, "repo", "set-default")

			if got.code != output.Usage || recordedBase(t) != "" {
				t.Errorf("got %d, recorded %q, stderr %q", got.code, recordedBase(t), got.stderr)
			}
		})
	}
	for name, args := range map[string][]string{
		"view and unset":       {"--view", "--unset"},
		"view with repository": {"up/r", "--view"},
		"argument and -R":      {"up/r", "-R", "other/r"},
		"invalid repository":   {"nope"},
	} {
		t.Run(name, func(t *testing.T) {
			gitRepo(t, "")

			got := run(t, opts{}, append([]string{"repo", "set-default"}, args...)...)

			if got.code != output.Usage {
				t.Errorf("got %d, stderr %q, want 2", got.code, got.stderr)
			}
		})
	}
}

func TestSetDefaultWithoutTerminalHintsTheFix(t *testing.T) {
	gitRepo(t, "")

	got := run(t, opts{}, "repo", "set-default")

	if !strings.Contains(got.stderr, "hint: run `ghm repo set-default owner/repo`") {
		t.Errorf("stderr = %q", got.stderr)
	}
}
