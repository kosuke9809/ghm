package commands

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// runIrreversible runs args against a root that also has an irreversible
// command "burn", whose --peek flag only reads, and reports whether burn ran.
func runIrreversible(t *testing.T, stdin string, interactive bool, args ...string) (code output.ExitCode, ran bool, stderr string) {
	t.Helper()
	var errOut bytes.Buffer
	a := &app{io: output.IO{In: strings.NewReader(stdin), Out: &bytes.Buffer{}, Err: &errOut, Interactive: interactive}}
	root := newRoot(a)
	burn := &cobra.Command{
		Use:         "burn",
		Annotations: map[string]string{categoryKey: categoryIrreversible},
		RunE:        func(*cobra.Command, []string) error { ran = true; return nil },
	}
	burn.Flags().Bool("peek", false, "")
	_ = burn.Flags().SetAnnotation("peek", categoryKey, []string{categoryRead})
	root.AddCommand(burn)
	guardWrites(a, burn)
	code = a.execute(t.Context(), root, args)
	return code, ran, errOut.String()
}

func TestIrreversibleCommandNeedsConsent(t *testing.T) {
	tests := []struct {
		name        string
		stdin       string
		interactive bool
		args        []string
		wantCode    output.ExitCode
		wantRan     bool
		wantStderr  string
	}{
		{"no terminal and no --yes", "y\n", false, []string{"burn"}, output.Usage, false, "--yes"},
		{"--yes", "", false, []string{"burn", "--yes"}, output.OK, true, ""},
		{"--dry-run", "", false, []string{"burn", "--dry-run"}, output.OK, true, ""},
		{"a flag that only reads", "", false, []string{"burn", "--peek"}, output.OK, true, ""},
		{"yes at the terminal", "y\n", true, []string{"burn"}, output.OK, true, "Continue? [y/N]"},
		{"no at the terminal", "n\n", true, []string{"burn"}, output.Usage, false, "cancelled"},
		{"nothing typed at the terminal", "", true, []string{"burn"}, output.Usage, false, "cancelled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, ran, stderr := runIrreversible(t, tt.stdin, tt.interactive, tt.args...)

			if code != tt.wantCode || ran != tt.wantRan || !strings.Contains(stderr, tt.wantStderr) {
				t.Errorf("got %d, ran %t, stderr %q; want %d, ran %t, stderr containing %q",
					code, ran, stderr, tt.wantCode, tt.wantRan, tt.wantStderr)
			}
		})
	}
}
