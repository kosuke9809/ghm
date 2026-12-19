package commands

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// bodyFlags are gh's flags for the text of a comment.
type bodyFlags struct{ text, file string }

func bindBody(cmd *cobra.Command) *bodyFlags {
	var f bodyFlags
	cmd.Flags().StringVarP(&f.text, "body", "b", "", "The comment body `text`")
	cmd.Flags().StringVarP(&f.file, "body-file", "F", "", "Read body text from `file` (use \"-\" to read from standard input)")
	cmd.MarkFlagsMutuallyExclusive("body", "body-file")
	return &f
}

// commentBody is the text cmd's flags give, or else one line typed at the
// terminal.
func (a *app) commentBody(cmd *cobra.Command, f *bodyFlags) (string, error) {
	body := f.text
	switch {
	case cmd.Flags().Changed("body-file"):
		var err error
		if body, err = a.readFile(f.file); err != nil {
			return "", err
		}
	case cmd.Flags().Changed("body"):
	case !a.io.Interactive:
		return "", output.UsageError("--body is required when stdin is not a terminal",
			"pass --body, or --body-file to read the text from a file, with - for stdin")
	default:
		fmt.Fprint(a.io.Err, "Body: ")
		body, _ = bufio.NewReader(a.io.In).ReadString('\n')
		body = strings.TrimSpace(body)
	}
	if strings.TrimSpace(body) == "" {
		return "", output.UsageError("the comment body is empty", "pass some text with --body or --body-file")
	}
	return body, nil
}
