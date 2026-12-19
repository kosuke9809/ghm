package commands

import (
	"slices"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kosuke9809/ghm/internal/output"
)

func TestEveryCommandRecordsItsCategory(t *testing.T) {
	valid := []string{categoryRead, categoryLocalWrite, categoryRemoteWrite, categoryIrreversible}
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Runnable() && !slices.Contains(valid, c.Annotations[categoryKey]) {
			t.Errorf("%s: %s = %q, want one of %v", c.CommandPath(), categoryKey, c.Annotations[categoryKey], valid)
		}
		if cat, ok := c.Annotations[categoryUnflaggedKey]; ok && !slices.Contains(valid, cat) {
			t.Errorf("%s: %s = %q, want one of %v", c.CommandPath(), categoryUnflaggedKey, cat, valid)
		}
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if values, ok := f.Annotations[categoryKey]; ok && (len(values) != 1 || !slices.Contains(valid, values[0])) {
				t.Errorf("%s --%s: %s = %q, want one of %v", c.CommandPath(), f.Name, categoryKey, values, valid)
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newRoot(&app{io: output.IO{}}))
}
