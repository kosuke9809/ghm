package commands

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	texttemplate "text/template"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/skill"
)

func newSkill(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "skill",
		Short:   "Make a Claude Code skill that teaches ghm",
		Example: "  ghm skill export > ~/.claude/skills/ghm/SKILL.md",
	}
	cmd.AddCommand(newSkillExport(a))
	return cmd
}

// exportedSkill is a SKILL.md, and the permission rules that go with it.
type exportedSkill struct {
	skill       string
	permissions permissions
}

// permissions is the value of permissions in Claude Code's settings.json.
type permissions struct {
	Allow []string `json:"allow"`
	Ask   []string `json:"ask"`
}

var skillExportFields = []output.Field[exportedSkill]{
	{Name: "skill", Get: func(s exportedSkill) any { return s.skill }},
	{Name: "permissions", Get: func(s exportedSkill) any { return s.permissions }},
}

func newSkillExport(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Print a SKILL.md for Claude Code that teaches ghm",
		Long: "Print a SKILL.md for Claude Code: when to use ghm, rules for agents, the exit codes, how ghm differs " +
			"from gh, and recipes. It names only the commands that this ghm has, so export it again after updating " +
			"ghm. Save it as ~/.claude/skills/ghm/SKILL.md for every project, or as .claude/skills/ghm/SKILL.md in " +
			"one repository.\n\n" +
			"stderr gets an example of permission rules for Claude Code's settings.json, from the categories: " +
			"read commands are allowed, remote-write and irreversible ones always ask, even when a broader rule " +
			"such as Bash(ghm *) allows them, and local-write ones get the usual prompt. With --json, stdout has " +
			"both, as skill and permissions.",
		Example: "  mkdir -p ~/.claude/skills/ghm && ghm skill export > ~/.claude/skills/ghm/SKILL.md\n" +
			"  ghm skill export --json permissions --jq .permissions",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, skillExportFields)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		s, err := exportSkill(cmd.Root(), a.cfg.Version)
		if err != nil {
			return err
		}
		if out.JSON() {
			return out.Print(a.io, s)
		}
		fmt.Fprint(a.io.Out, s.skill)
		settings, err := json.MarshalIndent(map[string]permissions{"permissions": s.permissions}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintf(a.io.Err, "\nPermission rules to merge into Claude Code's settings.json: read commands run without "+
			"asking, and remote-write and irreversible ones always ask.\n%s\n", settings)
		return nil
	}
	return cmd
}

// skillData is what the template of the SKILL.md shows.
type skillData struct {
	Version       string
	SchemaVersion int
	ExitCodes     []struct {
		Code    output.ExitCode
		Meaning string
	}
	GHExitCodes []struct{ GH, GHM string }
	// Same lists the commands that are as in gh. Differ has the others that
	// gh has, and Only those it lacks.
	Same         string
	Differ, Only []commandHelp
	Recipes      []recipe
}

var skillTemplate = texttemplate.Must(texttemplate.New("SKILL.md").
	Funcs(texttemplate.FuncMap{"inc": func(i int) int { return i + 1 }}).
	Parse(skill.Template))

// exportSkill makes the SKILL.md for the commands of root, leaving out each
// line that names a command root lacks.
func exportSkill(root *cobra.Command, version string) (exportedSkill, error) {
	d := skillData{Version: version, SchemaVersion: output.SchemaVersion, ExitCodes: output.ExitCodes, Recipes: recipesOf(root)}
	codes := ghExitCodes(hasStack(root))
	for _, gh := range slices.Sorted(maps.Keys(codes)) {
		d.GHExitCodes = append(d.GHExitCodes, struct{ GH, GHM string }{gh, codes[gh]})
	}
	var same []string
	for _, c := range everyCommand(root) {
		switch {
		case c.GH == "":
			c.Does = strings.TrimSpace(c.Does + ". " + c.GHNote)
			d.Only = append(d.Only, c)
		case c.GH == c.Command && c.GHNote == "":
			same = append(same, "`"+c.Command+"`")
		default:
			if c.GHNote == "" {
				c.GHNote = "The same, under another name."
			}
			d.Differ = append(d.Differ, c)
		}
	}
	d.Same = strings.Join(same, ", ")
	var b strings.Builder
	if err := skillTemplate.Execute(&b, d); err != nil {
		return exportedSkill{}, err
	}
	var lines []string
	for line := range strings.SplitAfterSeq(b.String(), "\n") {
		if _, ok := commandsIn(root, line); ok {
			lines = append(lines, line)
		}
	}
	return exportedSkill{skill: strings.Join(lines, ""), permissions: permissionsOf(root)}, nil
}

// everyCommand describes every command under root, each in full.
func everyCommand(root *cobra.Command) []commandHelp {
	var all []commandHelp
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if _, ok := c.Annotations[categoryKey]; ok {
			all = append(all, commandOf(c, false))
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return all
}

// permissionsOf allows the commands of root that only read, and asks for
// those that can change GitHub. Those that change only the local repository
// get the usual prompt.
func permissionsOf(root *cobra.Command) permissions {
	var p permissions
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if _, ok := c.Annotations[categoryKey]; ok {
			rule := "Bash(ghm " + commandName(c) + " *)"
			cats := categories(c)
			switch {
			case !slices.ContainsFunc(cats, func(cat string) bool { return cat != categoryRead }):
				p.Allow = append(p.Allow, rule)
			case slices.Contains(cats, categoryRemoteWrite) || slices.Contains(cats, categoryIrreversible):
				p.Ask = append(p.Ask, rule)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return p
}
