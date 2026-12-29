package commands

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kosuke9809/ghm/internal/output"
)

func newAgentHelp(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent-help",
		Short: "Describe every command in one JSON document, for agents",
		Long: "Print one JSON document that describes every command: what it does, its flags, its category and those " +
			"of its flags, and how it differs from gh. " +
			"It also has the exit codes, the categories, gh's exit codes in ghm's terms, and recipes for common " +
			"tasks. schema_version goes up only when a field is removed, renamed or changes meaning.\n\n" +
			"The output is JSON without --json too. For one command, or the commands of a group, add --help --json to it. " +
			"That also has the fields of its --json, what its exit codes mean and what each flag does.",
		Example: "  ghm agent-help\n" +
			"  ghm agent-help --jq '.commands[] | select(.category == \"read\") | .command'\n" +
			"  ghm pr create --help --json",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindJSON(cmd, helpDocFields)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return out.Print(a.io, helpOf(cmd.Root()))
	}
	return cmd
}

// helpAsked is the command whose help args ask for, or nil. It parses args on
// a root of its own, because parsing changes the flags.
func helpAsked(args []string) *cobra.Command {
	if !output.WantsJSON(args) {
		return nil
	}
	cmd, rest, err := newRoot(&app{}).Find(args)
	if err != nil {
		return nil
	}
	output.BindHelpJSON(cmd)
	cmd.InitDefaultHelpFlag()
	if cmd.ParseFlags(output.JSONArgs(cmd, rest)) != nil {
		return nil
	}
	if help, _ := cmd.Flags().GetBool("help"); !help {
		return nil
	}
	return cmd
}

// printHelp prints the --help --json of cmd.
func (a *app) printHelp(cmd *cobra.Command) output.ExitCode {
	if err := output.PrintJSON(a.io, cmd, helpDocFields, helpOf(cmd)); err != nil {
		failure := output.Classify(err)
		output.PrintError(a.io.Err, failure, true)
		return failure.Code
	}
	return output.OK
}

// helpDoc describes the commands under one command, or with the root, all
// of them.
type helpDoc struct {
	commands []commandHelp
	recipes  []recipe
	hasStack bool
}

// commandHelp is one command of a helpDoc.
type commandHelp struct {
	Command string `json:"command"`
	// SameAs names an earlier command that this one is the same as. The
	// other fields are left out then.
	SameAs            string            `json:"same_as,omitempty"`
	Args              string            `json:"args,omitempty"`
	Does              string            `json:"does,omitempty"`
	Category          string            `json:"category,omitempty"`
	CategoryUnflagged string            `json:"category_unflagged,omitempty"`
	FlagCategories    map[string]string `json:"flag_categories,omitempty"`
	Flags             []string          `json:"flags,omitempty"`
	Output            string            `json:"output,omitempty"`
	Fields            []string          `json:"fields,omitempty"`
	Exits             string            `json:"exits,omitempty"`
	GH                string            `json:"gh,omitempty"`
	GHNote            string            `json:"gh_note,omitempty"`
}

const helpAbout = "`<command> --help --json` describes one command, or those of a group, in full: it adds fields, " +
	"exits (what the exit codes mean beyond exit_codes) and what the flags do. category: see categories; " +
	"flag_categories: that with a flag; category_unflagged: that without any of them. output: array or " +
	"object, of which --json takes the fields, or json for GitHub's body. gh: the gh command that does the same, with the " +
	"flags listed, if any; gh_note: how ghm differs. same_as: a command that this one is. " +
	"PR: a number, URL or branch, or else the current branch's. Run a recipe's commands in " +
	"backquotes as written."

var categoryMeanings = map[string]string{
	categoryRead:         "changes nothing, here or on GitHub",
	categoryLocalWrite:   "changes only the local repository, in a way git can undo",
	categoryRemoteWrite:  "changes GitHub in a way that can be undone or corrected; runs without asking",
	categoryIrreversible: "cannot be undone, or its effect cannot be foreseen; needs --yes without a terminal",
}

var helpDocFields = []output.Field[helpDoc]{
	{Name: "schema_version", Get: func(helpDoc) any { return output.SchemaVersion }},
	{Name: "about", Get: func(helpDoc) any { return helpAbout }},
	{Name: "categories", Get: func(helpDoc) any { return categoryMeanings }},
	{Name: "exit_codes", Get: func(helpDoc) any {
		codes := map[output.ExitCode]string{}
		for _, c := range output.ExitCodes {
			codes[c.Code] = c.Meaning
		}
		return codes
	}},
	{Name: "gh_exit_codes", Get: func(d helpDoc) any { return ghExitCodes(d.hasStack) }},
	{Name: "common_flags", Get: func(helpDoc) any { return commonFlags }},
	{Name: "commands", Get: func(d helpDoc) any { return d.commands }},
	{Name: "recipes", Get: func(d helpDoc) any { return d.recipes }},
}

// commonFlags are the flags that commandHelp.Flags leaves out.
var commonFlags = []string{
	"--json[=fields]  Print JSON with these comma-separated fields, or all. Errors then go to stderr " +
		`as {"error":{"code","kind","message","hint",...}}. On every command with fields`,
	"--jq expression  Filter the JSON. Needs --json",
	"-R, --repo [HOST/]OWNER/REPO  Select the base repository. On every command",
	"--dry-run  Show what would change, changing nothing. On every command that can write",
	"--yes  Run without asking; needed without a terminal. On every command that can be irreversible",
	"-h, --help  With --json, this document for the command, or those under it",
}

// helpOf describes the commands under top. Under the root, which is all of
// them, it leaves out what only a caller of one command needs, to keep the
// document short: the fields, the exit codes and what the flags do.
func helpOf(top *cobra.Command) helpDoc {
	var d helpDoc
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if _, ok := c.Annotations[categoryKey]; ok {
			d.commands = append(d.commands, sameAs(d.commands, commandOf(c, top != top.Root())))
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(top)
	root := top.Root()
	if top == root {
		// After sameAs, which compares the commands in full.
		for i := range d.commands {
			d.commands[i].Fields, d.commands[i].Exits = nil, ""
		}
	}
	d.hasStack = hasStack(root)
	for _, r := range recipesOf(root) {
		uses, _ := commandsIn(root, strings.Join(r.Steps, "\n"))
		if top == root || slices.ContainsFunc(uses, func(path string) bool {
			return slices.ContainsFunc(d.commands, func(c commandHelp) bool { return c.Command == path })
		}) {
			d.recipes = append(d.recipes, r)
		}
	}
	return d
}

// hasStack reports whether root has the stack commands.
func hasStack(root *cobra.Command) bool {
	c, _, err := root.Find([]string{"stack"})
	return err == nil && c != root
}

// sameAs is c, or when it is the same as one of earlier but for its name, a
// pointer to that one.
func sameAs(earlier []commandHelp, c commandHelp) commandHelp {
	for _, e := range earlier {
		name := e.Command
		e.Command = c.Command
		if e.SameAs == "" && reflect.DeepEqual(e, c) {
			return commandHelp{Command: c.Command, SameAs: name}
		}
	}
	return c
}

// commandName is c's path without "ghm".
func commandName(c *cobra.Command) string {
	return strings.TrimPrefix(c.CommandPath(), c.Root().Name()+" ")
}

func commandOf(c *cobra.Command, usage bool) commandHelp {
	name := commandName(c)
	args := strings.TrimSpace(strings.TrimPrefix(c.Use, c.Name()))
	if !usage {
		args = strings.ReplaceAll(args, "<number> | <url> | <branch>", "PR")
	}
	h := commandHelp{
		Command:           name,
		Args:              args,
		Does:              c.Short,
		Category:          c.Annotations[categoryKey],
		CategoryUnflagged: c.Annotations[categoryUnflaggedKey],
		Exits:             exitsOf(c.Long),
		GH:                ghCommands[name].name,
		GHNote:            ghCommands[name].note,
	}
	fields, list, hasFields := output.JSONFields(c)
	if hasFields {
		h.Output, h.Fields = "object", fields
		if list {
			h.Output = "array"
		}
	} else if c.Flags().Lookup("jq") != nil {
		h.Output = "json"
	}
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if cat, ok := f.Annotations[categoryKey]; ok {
			if h.FlagCategories == nil {
				h.FlagCategories = map[string]string{}
			}
			h.FlagCategories["--"+f.Name] = cat[0]
		}
		common := f.Name == "help" || f.Name == "dry-run" || f.Name == "yes" ||
			hasFields && (f.Name == "json" || f.Name == "jq")
		if !common && !f.Hidden {
			h.Flags = append(h.Flags, flagLine(f, usage))
		}
	})
	return h
}

// flagLine is f as --help shows it, on one line, or without usage only up
// to its value.
func flagLine(f *pflag.Flag, usage bool) string {
	var b strings.Builder
	if f.Shorthand != "" {
		fmt.Fprintf(&b, "-%s, ", f.Shorthand)
	}
	b.WriteString("--" + f.Name)
	value, text := pflag.UnquoteUsage(f)
	if value != "" {
		b.WriteString(" " + value)
	}
	if !usage {
		return b.String()
	}
	b.WriteString("  " + text)
	if !slices.Contains([]string{"", "0", "false", "[]", "0s"}, f.DefValue) {
		if value == "string" {
			fmt.Fprintf(&b, " (default %q)", f.DefValue)
		} else {
			fmt.Fprintf(&b, " (default %s)", f.DefValue)
		}
	}
	return b.String()
}

var exitMention = regexp.MustCompile(`\b[Ee]xits? \d`)

// exitsOf is what long says about exit codes: each paragraph that starts with
// "Exits", and elsewhere each sentence that names an exit code, after the
// sentence before it.
func exitsOf(long string) string {
	var out []string
	for p := range strings.SplitSeq(long, "\n\n") {
		if strings.HasPrefix(p, "Exits ") {
			out = append(out, p)
			continue
		}
		s := sentences(p)
		for i := range s {
			if !exitMention.MatchString(s[i]) {
				continue
			}
			if i > 0 && (len(out) == 0 || out[len(out)-1] != s[i-1]) {
				out = append(out, s[i-1])
			}
			out = append(out, s[i])
		}
	}
	return strings.Join(out, " ")
}

// sentences splits p after each full stop that a space and a capital letter,
// a hyphen or a backquote follow.
func sentences(p string) []string {
	var out []string
	start := 0
	for i := 0; i+2 < len(p); i++ {
		next := rune(p[i+2])
		if p[i] == '.' && p[i+1] == ' ' && (unicode.IsUpper(next) || next == '-' || next == '`') {
			out = append(out, p[start:i+1])
			start = i + 2
		}
	}
	return append(out, p[start:])
}
