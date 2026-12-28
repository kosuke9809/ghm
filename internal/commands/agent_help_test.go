package commands

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// runGHM runs ghm with args and no API, and returns stdout and the exit code.
func runGHM(t *testing.T, args ...string) (string, output.ExitCode) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), output.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, args, Config{Version: "test"})
	if code != output.OK {
		t.Logf("stderr: %s", stderr.String())
	}
	return stdout.String(), code
}

type helpJSON struct {
	SchemaVersion int `json:"schema_version"`
	Commands      []commandHelp
	Recipes       []recipe
}

func decodeHelp(t *testing.T, stdout string) helpJSON {
	t.Helper()
	var doc helpJSON
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("not JSON: %v: %s", err, stdout)
	}
	return doc
}

// runnable are the commands under root, by name.
func runnable(root *cobra.Command) map[string]*cobra.Command {
	all := map[string]*cobra.Command{}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Runnable() {
			all[commandName(c)] = c
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return all
}

func TestAgentHelpDescribesEveryCommandOnce(t *testing.T) {
	stdout, code := runGHM(t, "agent-help")

	doc := decodeHelp(t, stdout)
	if code != output.OK || doc.SchemaVersion != output.SchemaVersion {
		t.Fatalf("got %d, schema_version %d", code, doc.SchemaVersion)
	}
	want := runnable(newRoot(&app{}))
	seen := map[string]bool{}
	for _, c := range doc.Commands {
		cmd, ok := want[c.Command]
		switch {
		case !ok || seen[c.Command]:
			t.Errorf("%q is no command, or is there twice", c.Command)
		case c.SameAs == "" && (c.Category != cmd.Annotations[categoryKey] || c.Does != cmd.Short):
			t.Errorf("%s: category %q, does %q; want %q, %q", c.Command, c.Category, c.Does, cmd.Annotations[categoryKey], cmd.Short)
		}
		seen[c.Command] = true
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("%s is missing", name)
		}
	}
}

// An agent reads agent-help in one call. Claude Code shows up to 30,000
// characters of a command's output, and keeps the rest in a file.
func TestAgentHelpFitsInOneRead(t *testing.T) {
	stdout, _ := runGHM(t, "agent-help")

	if len(stdout) > 30000 {
		t.Errorf("agent-help prints %d bytes, more than an agent reads at once", len(stdout))
	}
}

func TestHelpJSONSaysWhatExitCodesMean(t *testing.T) {
	for name, want := range map[string]string{
		"ci status": "10 while any is still pending",
		"wait ci":   "124 at --timeout",
		"pr create": "a different --base exits 9",
		"pr ready":  "A pull request that is in the wanted state already is left as it is, and that is a success. A closed or merged one exits 9.",
	} {
		stdout, _ := runGHM(t, append(strings.Fields(name), "--help", "--json")...)

		if exits := decodeHelp(t, stdout).Commands[0].Exits; !strings.Contains(exits, want) {
			t.Errorf("%s: exits %q, want it to say %q", name, exits, want)
		}
	}
}

// agent-help is for choosing a command. What only a caller of one needs is in
// that command's --help --json, so that agent-help has room for new commands.
func TestAgentHelpLeavesFieldsAndExitsToHelpJSON(t *testing.T) {
	stdout, _ := runGHM(t, "agent-help")

	for _, c := range decodeHelp(t, stdout).Commands {
		if c.Fields != nil || c.Exits != "" {
			t.Errorf("%s: fields %v, exits %q, want neither", c.Command, c.Fields, c.Exits)
		}
	}
	stdout, _ = runGHM(t, "pr", "create", "--help", "--json")
	if c := decodeHelp(t, stdout).Commands[0]; !slices.Contains(c.Fields, "existing") || c.Exits == "" {
		t.Errorf("pr create --help --json: fields %v, exits %q, want both", c.Fields, c.Exits)
	}
}

func TestAgentHelpGivesFlagsAndCategories(t *testing.T) {
	stdout, _ := runGHM(t, "agent-help")

	var create, api commandHelp
	for _, c := range decodeHelp(t, stdout).Commands {
		switch c.Command {
		case "pr create":
			create = c
		case "api":
			api = c
		}
	}
	if create.Output != "object" || !slices.Contains(create.Flags, "-t, --title string") ||
		create.FlagCategories["--web"] != categoryRead || slices.ContainsFunc(create.Flags, func(f string) bool { return strings.HasPrefix(f, "--dry-run") }) {
		t.Errorf("pr create: %+v", create)
	}
	if api.Category != categoryIrreversible || api.CategoryUnflagged != categoryRead || api.Output != "json" || !slices.Contains(api.Flags, "--jq expression") {
		t.Errorf("api: %+v", api)
	}
}

func TestSameCommandIsDescribedOnce(t *testing.T) {
	stdout, _ := runGHM(t, "agent-help")

	for _, c := range decodeHelp(t, stdout).Commands {
		if c.Command == "pr checks" && (c.SameAs != "ci status" || c.Flags != nil) {
			t.Errorf("pr checks: %+v, want same_as ci status alone", c)
		}
	}
}

func TestHelpJSONDescribesTheCommandsUnderOne(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"pr", "create", "--help", "--json"}, []string{"pr create"}},
		{[]string{"pr", "diff", "-h", "--json"}, []string{"pr diff"}},
		{[]string{"wait", "--json", "--help"}, []string{"wait ci", "wait event", "wait mergeable", "wait review"}},
	} {
		stdout, code := runGHM(t, tc.args...)

		var got []string
		for _, c := range decodeHelp(t, stdout).Commands {
			got = append(got, c.Command)
		}
		if code != output.OK || !slices.Equal(got, tc.want) {
			t.Errorf("%v: got %d %v, want %v", tc.args, code, got, tc.want)
		}
	}
}

func TestHelpJSONHasWhatFlagsDo(t *testing.T) {
	stdout, _ := runGHM(t, "pr", "create", "--help", "--json")

	if flags := decodeHelp(t, stdout).Commands[0].Flags; !slices.Contains(flags, "-t, --title string  Title for the pull request") {
		t.Errorf("flags: %q", flags)
	}
}

func TestHelpJSONTakesJQ(t *testing.T) {
	stdout, code := runGHM(t, "pr", "diff", "--help", "--json", "--jq", ".commands[0].command")

	if code != output.OK || stdout != "pr diff\n" {
		t.Errorf("got %d %q", code, stdout)
	}
}

func TestRootHelpJSONIsAgentHelp(t *testing.T) {
	agentHelp, _ := runGHM(t, "agent-help")
	help, code := runGHM(t, "--help", "--json")

	if code != output.OK || help != agentHelp {
		t.Errorf("got %d, and ghm --help --json differs from ghm agent-help", code)
	}
}

func TestHelpJSONLeavesAFlagValueAlone(t *testing.T) {
	cmd := helpAsked([]string{"wait", "review", "--from", "--help", "--json"})

	if cmd != nil {
		t.Errorf("got help for %s, but --help is the value of --from", cmd.CommandPath())
	}
}

func TestRecipesRunAsWritten(t *testing.T) {
	root := newRoot(&app{})
	for _, r := range recipesOf(root) {
		for _, m := range ghmSpan.FindAllStringSubmatch(strings.Join(r.Steps, "\n"), -1) {
			c, args, err := newRoot(&app{}).Find(strings.Fields(m[1]))
			if err == nil {
				output.BindHelpJSON(c)
				err = c.ParseFlags(output.JSONArgs(c, args))
			}
			if err == nil {
				err = c.ValidateArgs(c.Flags().Args())
			}
			if err != nil {
				t.Errorf("%s: `ghm %s`: %v", r.Name, m[1], err)
			}
		}
	}
}

func TestRecipeAppearsOnceItsCommandsExist(t *testing.T) {
	const stacked = "Fix a pull request in a stack"
	has := func(root *cobra.Command) bool {
		return slices.ContainsFunc(recipesOf(root), func(r recipe) bool { return r.Name == stacked })
	}
	root := newRoot(&app{})
	if has(root) {
		t.Skip("ghm has every command of the recipe already")
	}
	addCommand(root, "stack rebase")
	addCommand(root, "stack submit")

	if !has(root) {
		t.Errorf("%q is missing with every command it uses", stacked)
	}
}

// addCommand adds a command at path to root, unless root has it.
func addCommand(root *cobra.Command, path string) {
	parent := root
	for _, name := range strings.Fields(path) {
		c, _, err := parent.Find([]string{name})
		if err != nil || c == parent {
			c = &cobra.Command{Use: name}
			parent.AddCommand(c)
		}
		parent = c
	}
	parent.Run = func(*cobra.Command, []string) {}
	parent.Annotations = map[string]string{categoryKey: categoryRead}
}

func TestAgentHelpNamesOnlyCommandsThatExist(t *testing.T) {
	stdout, _ := runGHM(t, "agent-help")

	if _, ok := commandsIn(newRoot(&app{}), stdout); !ok {
		t.Errorf("agent-help names a command that ghm does not have")
	}
	for _, r := range hiddenRecipes(newRoot(&app{})) {
		if strings.Contains(stdout, r) {
			t.Errorf("agent-help has the recipe %q, whose commands ghm lacks", r)
		}
	}
}

// hiddenRecipes are the names of the recipes that root lacks a command of.
func hiddenRecipes(root *cobra.Command) []string {
	var hidden []string
	for _, r := range recipes {
		if !slices.ContainsFunc(recipesOf(root), func(shown recipe) bool { return shown.Name == r.Name }) {
			hidden = append(hidden, r.Name)
		}
	}
	return hidden
}

func TestEveryCommandSaysWhatItIsInGH(t *testing.T) {
	for name := range runnable(newRoot(&app{})) {
		if _, ok := ghCommands[name]; !ok {
			t.Errorf("%s: add it to ghCommands, with the gh command that does the same, if any", name)
		}
	}
}
