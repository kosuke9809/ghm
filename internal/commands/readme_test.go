package commands

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

var updateREADME = flag.Bool("update-readme", false, "rewrite the command table of README.md")

const (
	readmeBegin = "<!-- BEGIN commands -->\n"
	readmeEnd   = "<!-- END commands -->"
)

// awaited names commands that may be missing from the table until the next
// make generate, so that merging a pull request that adds one leaves main
// passing. make generate keeps only the names that are no commands yet.
var awaited = regexp.MustCompile(`<!-- may be missing until the next make generate: (.*) -->\n`)

func TestREADMEListsEveryCommand(t *testing.T) {
	path := filepath.Join("..", "..", "README.md")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before, rest, begun := strings.Cut(string(b), readmeBegin)
	table, after, ended := strings.Cut(rest, readmeEnd)
	if !begun || !ended {
		t.Fatalf("README.md lacks %q and %q", readmeBegin, readmeEnd)
	}
	var pending []string
	if m := awaited.FindStringSubmatch(table); m != nil {
		pending = strings.Split(m[1], ", ")
	}
	all := readmeRows(newRoot(&app{}))
	if *updateREADME {
		pending = slices.DeleteFunc(pending, func(name string) bool {
			return slices.ContainsFunc(all, func(c commandHelp) bool { return c.Command == name })
		})
		if err := os.WriteFile(path, []byte(before+readmeBegin+commandTable(all, pending)+readmeEnd+after), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	listed := slices.DeleteFunc(all, func(c commandHelp) bool {
		return slices.Contains(pending, c.Command) && !strings.Contains(table, "| `ghm "+c.Command+"` |")
	})
	if want := commandTable(listed, pending); table != want {
		t.Errorf("the command table of README.md is out of date; run make generate\ngot:\n%s\nwant:\n%s", table, want)
	}
}

// readmeRows are every command under root, each in full.
func readmeRows(root *cobra.Command) []commandHelp {
	var rows []commandHelp
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if _, ok := c.Annotations[categoryKey]; ok {
			rows = append(rows, commandOf(c, false))
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	return rows
}

func commandTable(rows []commandHelp, pending []string) string {
	var b strings.Builder
	if len(pending) > 0 {
		fmt.Fprintf(&b, "<!-- may be missing until the next make generate: %s -->\n", strings.Join(pending, ", "))
	}
	b.WriteString("| Command | What it does | Category |\n| --- | --- | --- |\n")
	for _, c := range rows {
		fmt.Fprintf(&b, "| `ghm %s` | %s | %s |\n", c.Command, strings.ReplaceAll(c.Does, "|", `\|`), categoryText(c))
	}
	return b.String()
}

// categoryText is c's category, with how its flags change it.
func categoryText(c commandHelp) string {
	flags := map[string][]string{}
	for _, f := range slices.Sorted(maps.Keys(c.FlagCategories)) {
		if cat := c.FlagCategories[f]; cat != c.Category || c.CategoryUnflagged != "" {
			flags[cat] = append(flags[cat], "`"+f+"`")
		}
	}
	if c.CategoryUnflagged != "" {
		return fmt.Sprintf("%s; %s without %s", c.Category, c.CategoryUnflagged, strings.Join(flags[c.Category], ", "))
	}
	text := c.Category
	for _, cat := range slices.Sorted(maps.Keys(flags)) {
		text += fmt.Sprintf("; %s with %s", cat, strings.Join(flags[cat], ", "))
	}
	return text
}
