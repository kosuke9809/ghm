package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// bodyFlags are gh's flags for the text of a comment or an issue.
type bodyFlags struct{ text, file string }

// bindBody adds the flags for a text that what describes, such as "The comment
// body".
func bindBody(cmd *cobra.Command, what string) *bodyFlags {
	var f bodyFlags
	cmd.Flags().StringVarP(&f.text, "body", "b", "", what+" `text`")
	cmd.Flags().StringVarP(&f.file, "body-file", "F", "", "Read body text from `file` (use \"-\" to read from standard input)")
	cmd.MarkFlagsMutuallyExclusive("body", "body-file")
	return &f
}

// commentBody is the text cmd's flags give, or else one line typed at the
// terminal.
func (a *app) commentBody(cmd *cobra.Command, f *bodyFlags) (string, error) {
	body, given, err := a.flagBody(cmd, f)
	switch {
	case err != nil:
		return "", err
	case given:
	case !a.io.Interactive:
		return "", errNoBody
	default:
		body = a.askLine("Body: ")
	}
	return body, checkBody(body)
}

// flagBody is the text cmd's flags give. given is false without any of them.
func (a *app) flagBody(cmd *cobra.Command, f *bodyFlags) (body string, given bool, err error) {
	if cmd.Flags().Changed("body-file") {
		body, err = a.readFile(f.file)
		return body, true, err
	}
	return f.text, cmd.Flags().Changed("body"), nil
}

var errNoBody = output.UsageError("--body is required when stdin is not a terminal",
	"pass --body, or --body-file to read the text from a file, with - for stdin")

func checkBody(body string) error {
	if strings.TrimSpace(body) == "" {
		return output.UsageError("the comment body is empty", "pass some text with --body or --body-file")
	}
	return nil
}

// askLine asks for one line at the terminal.
func (a *app) askLine(prompt string) string {
	fmt.Fprint(a.io.Err, prompt)
	return a.readLine()
}
