package commands

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func TestSkillExportPrintsASkillAndPermissions(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), output.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, []string{"skill", "export"}, Config{Version: "1.2.3"})

	front, body, ok := strings.Cut(strings.TrimPrefix(stdout.String(), "---\n"), "\n---\n")
	if code != output.OK || !ok || !strings.HasPrefix(front, "name: ghm\ndescription: ") {
		t.Fatalf("got %d, no frontmatter with a name and description:\n%s", code, stdout.String())
	}
	if description := strings.TrimPrefix(front, "name: ghm\ndescription: "); len(description) > 1536 || strings.ContainsAny(description, "<>") {
		t.Errorf("Claude Code cuts a description at 1,536 characters and escapes angle brackets: %q", description)
	}
	if !strings.Contains(body, "ghm 1.2.3, schema_version 1") || !strings.Contains(body, "| 124 | timed out waiting; the state so far is on stdout") {
		t.Errorf("the skill lacks the version or the exit codes:\n%s", body)
	}
	var settings struct{ Permissions permissions }
	if _, example, _ := strings.Cut(stderr.String(), "\n{"); json.Unmarshal([]byte("{"+example), &settings) != nil || len(settings.Permissions.Allow) == 0 {
		t.Errorf("stderr has no permission example: %q", stderr.String())
	}
}

func TestSkillExportJSONHasBoth(t *testing.T) {
	stdout, code := runGHM(t, "skill", "export", "--json")

	var got struct {
		Skill       string
		Permissions permissions
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil || code != output.OK || !strings.HasPrefix(got.Skill, "---\n") || len(got.Permissions.Ask) == 0 {
		t.Errorf("got %d %v %q", code, err, stdout)
	}
}

func TestSkillNamesOnlyCommandsThatExist(t *testing.T) {
	root := newRoot(&app{})
	s, err := exportSkill(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := commandsIn(root, s.skill); !ok {
		t.Errorf("the skill names a command that ghm does not have")
	}
	for _, r := range hiddenRecipes(root) {
		if strings.Contains(s.skill, r) {
			t.Errorf("the skill has the recipe %q, whose commands ghm lacks", r)
		}
	}
}

func TestSkillRuleAppearsOnceItsCommandExists(t *testing.T) {
	root := newRoot(&app{})
	addCommand(root, "pr sync")

	s, err := exportSkill(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.skill, "On exit 7, resolve the conflicts") {
		t.Errorf("the rule for pr sync is missing although ghm has pr sync")
	}
}

func TestSkillPermissionsAllowOnlyReads(t *testing.T) {
	root := newRoot(&app{})
	p := permissionsOf(root)

	for name, c := range runnable(root) {
		rule := "Bash(ghm " + name + " *)"
		cats := categories(c)
		allowed, asked := slices.Contains(p.Allow, rule), slices.Contains(p.Ask, rule)
		reads := !slices.ContainsFunc(cats, func(cat string) bool { return cat != categoryRead })
		remote := slices.Contains(cats, categoryRemoteWrite) || slices.Contains(cats, categoryIrreversible)
		if allowed != reads || asked != remote {
			t.Errorf("%s with categories %v: allowed %v, asked %v", name, cats, allowed, asked)
		}
	}
}
