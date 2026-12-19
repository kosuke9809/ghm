package commands

import (
	"bufio"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kosuke9809/ghm/internal/output"
)

// categories are every category c can run in: its own, those of its flags,
// and that without them.
func categories(c *cobra.Command) []string {
	var all []string
	for _, key := range []string{categoryKey, categoryUnflaggedKey} {
		if cat, ok := c.Annotations[key]; ok {
			all = append(all, cat)
		}
	}
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		all = append(all, f.Annotations[categoryKey]...)
	})
	return all
}

// invocationCategory is the category of cmd as invoked: that of a flag given
// that has one, else the command's category without such flags, if it has
// one, else its own.
func invocationCategory(cmd *cobra.Command) string {
	cat, flagged := cmd.Annotations[categoryKey], false
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if values, ok := f.Annotations[categoryKey]; ok {
			cat, flagged = values[0], true
		}
	})
	if unflagged, ok := cmd.Annotations[categoryUnflaggedKey]; ok && !flagged {
		return unflagged
	}
	return cat
}

// guardWrites gives every command that can write --dry-run, and every one
// that can be irreversible --yes.
func guardWrites(a *app, c *cobra.Command) {
	cats := categories(c)
	if slices.ContainsFunc(cats, func(cat string) bool { return cat != categoryRead }) {
		c.Flags().BoolVar(&a.dryRun, "dry-run", false, "Show what would change without changing anything")
	}
	if slices.Contains(cats, categoryIrreversible) {
		c.Flags().BoolVar(&a.yes, "yes", false, "Run without asking for confirmation; required without a terminal")
	}
	for _, sub := range c.Commands() {
		guardWrites(a, sub)
	}
}

// confirm lets an irreversible run go ahead only with --yes, or with a yes
// typed at the terminal.
func (a *app) confirm(cmd *cobra.Command) error {
	if invocationCategory(cmd) != categoryIrreversible || a.yes || a.dryRun {
		return nil
	}
	if !a.io.Interactive {
		return &output.Error{Code: output.Usage, Kind: "confirmation_required",
			Message: fmt.Sprintf("`%s` cannot be undone, and stdin is not a terminal to confirm it", cmd.CommandPath()),
			Hint:    "pass --yes to run it, or --dry-run to see what it would do"}
	}
	fmt.Fprintf(a.io.Err, "`%s` cannot be undone. Continue? [y/N] ", cmd.CommandPath())
	line, _ := bufio.NewReader(a.io.In).ReadString('\n')
	if answer := strings.ToLower(strings.TrimSpace(line)); answer == "y" || answer == "yes" {
		return nil
	}
	return &output.Error{Code: output.Usage, Kind: "cancelled", Message: "cancelled"}
}
