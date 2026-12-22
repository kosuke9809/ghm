package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// maxListedFiles is how many files of a pull request GitHub lists at most.
const maxListedFiles = 3000

func newPRDiff(a *app) *cobra.Command {
	var nameOnly, patch bool
	var color string
	cmd := &cobra.Command{
		Use:   "diff [<number> | <url> | <branch>]",
		Short: "Show the changes in a pull request",
		Long: "Show the changes in a pull request as a unified diff.\n\n" +
			"Without an argument, show the pull request whose head is the current branch, preferring an open one.\n\n" +
			"At a terminal or in color, control characters in the diff show as ^X, so that a pull request cannot " +
			"drive your terminal. Otherwise the diff is exactly what GitHub sends.\n\n" +
			"GitHub refuses to make a very large diff. --name-only still works then.",
		Example: "  ghm pr diff\n" +
			"  ghm pr diff 123 --name-only\n" +
			"  ghm pr diff 123 --patch | git am\n" +
			"  ghm pr diff 123 --color always | less -R",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	cmd.Flags().BoolVar(&nameOnly, "name-only", false, "Show only the names of the changed files")
	cmd.Flags().BoolVar(&patch, "patch", false, "Show one patch per commit, with its message, as git format-patch does")
	cmd.Flags().StringVar(&color, "color", "auto", "Use color: {always|never|auto}; auto is only at a terminal")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		colored, err := a.useColor(color)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		if nameOnly {
			return a.printChangedFiles(ctx, t)
		}
		raw := github.RawOptions{Type: github.Diff}
		if patch {
			raw.Type = github.Patch
		}
		diff, _, err := t.client.PullRequests.GetRaw(ctx, t.base.Owner, t.base.Name, t.number, raw)
		if refused, ok := errors.AsType[*github.ErrorResponse](err); ok && refused.Response.StatusCode == http.StatusNotAcceptable {
			return diffTooLarge(t, refused.Message)
		}
		if err != nil {
			return err
		}
		if colored || a.io.Terminal {
			diff = diffForTerminal(diff, colored)
		}
		if a.io.Terminal {
			diff = output.VisibleBidi(diff)
		}
		_, err = io.WriteString(output.Raw(a.io.Out), diff)
		return err
	}
	return cmd
}

func (a *app) useColor(when string) (bool, error) {
	switch when {
	case "always":
		return true, nil
	case "never":
		return false, nil
	case "auto":
		return a.io.Terminal && os.Getenv("NO_COLOR") == "", nil
	}
	return false, output.UsageError(fmt.Sprintf("invalid --color %q", when), "use one of always, never, auto")
}

func diffTooLarge(t prTarget, reason string) error {
	return &output.Error{Code: output.Unexpected, Kind: "diff_too_large",
		Message: fmt.Sprintf("GitHub refused to make the diff of pull request #%d: %s", t.number, reason),
		Hint: fmt.Sprintf("list the files with `ghm pr diff %d -R %s --name-only`, and read their patches with "+
			"`ghm api repos/%s/pulls/%d/files --paginate`", t.number, t.base, t.base, t.number)}
}

// printChangedFiles prints one name per line. It asks for the list of files
// rather than the diff, because GitHub has that for a diff it refuses to make.
func (a *app) printChangedFiles(ctx context.Context, t prTarget) error {
	listed := 0
	for f, err := range t.client.PullRequests.ListFilesIter(ctx, t.base.Owner, t.base.Name, t.number, &github.ListOptions{PerPage: 100}) {
		if err != nil {
			return err
		}
		name := f.GetFilename()
		if strings.ContainsFunc(name, unicode.IsControl) {
			name = strconv.Quote(name)
		}
		fmt.Fprintln(a.io.Out, name)
		listed++
	}
	if listed >= maxListedFiles {
		fmt.Fprintf(a.io.Err, "warning: GitHub lists at most %d files of a pull request, so some may be missing\n", maxListedFiles)
	}
	return nil
}

const (
	colorHeader  = "\x1b[1;37m"
	colorAdded   = "\x1b[32m"
	colorRemoved = "\x1b[31m"
	colorReset   = "\x1b[m"
)

// diffForTerminal makes the control characters in diff visible and, when
// colored, colors its lines the way gh does.
func diffForTerminal(diff string, colored bool) string {
	var b strings.Builder
	for line := range strings.Lines(diff) {
		text, ending := line, ""
		for _, e := range []string{"\r\n", "\n"} {
			if t, ok := strings.CutSuffix(line, e); ok {
				text, ending = t, e
				break
			}
		}
		color := ""
		if colored {
			color = lineColor(text)
		}
		b.WriteString(color)
		for _, r := range text {
			writeVisible(&b, r)
		}
		if color != "" {
			b.WriteString(colorReset)
		}
		b.WriteString(ending)
	}
	return b.String()
}

func lineColor(line string) string {
	for _, prefix := range []string{"+++", "---", "diff", "index"} {
		if strings.HasPrefix(line, prefix) {
			return colorHeader
		}
	}
	switch {
	case strings.HasPrefix(line, "+"):
		return colorAdded
	case strings.HasPrefix(line, "-"):
		return colorRemoved
	}
	return ""
}

// writeVisible writes r, or ^X when r is a control character other than tab.
func writeVisible(b *strings.Builder, r rune) {
	if r == '\t' || !unicode.IsControl(r) {
		b.WriteRune(r)
		return
	}
	// C1 controls, U+0080 to U+009F, are ESC followed by the C0 one 0x40 up.
	if r >= 0x80 {
		b.WriteString("^[")
		b.WriteRune(r - 0x40)
		return
	}
	b.WriteByte('^')
	b.WriteRune(r ^ 0x40)
}
