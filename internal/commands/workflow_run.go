package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

func newWorkflow(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "workflow",
		Short:   "Work with GitHub Actions workflows",
		Example: "  ghm workflow run deploy.yml --ref my-branch -f environment=staging",
	}
	cmd.AddCommand(newWorkflowRun(a))
	return cmd
}

func newWorkflowRun(a *app) *cobra.Command {
	var ref string
	var in workflowInputs
	cmd := &cobra.Command{
		Use:   "run {<workflow-id> | <workflow-name> | <file>}",
		Short: "Run a workflow by creating a workflow_dispatch event",
		Long: "Start a run of a GitHub Actions workflow, and print the run's URL, which ends in its ID. " +
			"ghm does not wait for the run; `ghm run watch <run-id>` does. Each call starts another run. " +
			"The workflow needs an on.workflow_dispatch trigger.\n\n" +
			"Give the workflow's inputs with -f/--raw-field and -F/--field, or as JSON on stdin with --json. " +
			"GitHub uses the defaults in the workflow file for the others.\n\n" +
			"--json is the flag of gh workflow run. It reads the inputs from stdin, so it takes no fields, and " +
			"there is no --jq. The output is still the run's URL, but as with --json elsewhere in ghm, an error " +
			"and the plan of --dry-run are JSON.",
		Example: "  ghm workflow run deploy.yml\n" +
			"  ghm workflow run deploy.yml --ref my-branch\n" +
			"  ghm workflow run \"Deploy app\" -f environment=staging -F notes=@notes.md\n" +
			"  echo '{\"environment\":\"staging\"}' | ghm workflow run deploy.yml --json\n" +
			"  ghm workflow run deploy.yml -f environment=staging --dry-run",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 && in.json {
				return output.UsageError("--json takes no fields here: it reads the workflow's inputs from stdin", jsonInputsHint)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	flags := cmd.Flags()
	flags.StringVarP(&ref, "ref", "r", "", "The `branch` or tag with the version of the workflow file to run (default: the default branch)")
	flags.StringArrayVarP(&in.rawFields, "raw-field", "f", nil, "Add an input in `key=value` format")
	flags.StringArrayVarP(&in.fields, "field", "F", nil, "Add an input in `key=value` format (use \"@<path>\" or \"@-\" to read value from file or stdin)")
	flags.BoolVar(&in.json, "json", false, "Read the inputs as a JSON object from stdin")
	cmd.MarkFlagsMutuallyExclusive("json", "raw-field")
	cmd.MarkFlagsMutuallyExclusive("json", "field")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		inputs, err := a.readInputs(&in)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		base, c, err := a.baseClient(ctx, repo.Repo{})
		if err != nil {
			return err
		}
		ref, err := baseBranch(ctx, c, base, ref)
		if err != nil {
			return err
		}
		w, err := findWorkflow(ctx, c, base, args[0])
		if err != nil {
			return err
		}
		// From API version 2026-03-10 on, GitHub always returns the run and
		// return_run_details is gone.
		body := map[string]any{"ref": ref, "return_run_details": true}
		if len(inputs) > 0 {
			body["inputs"] = inputs
		}
		file := path.Base(w.GetPath())
		a.log.Repo, a.log.Target = base.String(), file+"@"+ref
		var started github.WorkflowDispatchRunDetails
		if _, err := a.send(ctx, c, request{Method: http.MethodPost,
			Path: fmt.Sprintf("repos/%s/actions/workflows/%d/dispatches", base, w.GetID()),
			Body: body}, &started); err != nil || a.dryRun {
			return err
		}
		if started.GetHTMLURL() == "" {
			fmt.Fprintf(a.io.Err, "GitHub started a run but did not say which; see https://%s/%s/actions/workflows/%s\n",
				base.Host, base, url.PathEscape(file))
			return nil
		}
		a.log.Result.URL = started.GetHTMLURL()
		fmt.Fprintln(a.io.Out, started.GetHTMLURL())
		return nil
	}
	return cmd
}

// workflowInputs are gh's flags for the inputs of a workflow.
type workflowInputs struct {
	rawFields, fields []string
	json              bool
}

const jsonInputsHint = `pipe an object whose values are strings, such as {"environment":"staging"}, or leave out --json to use the workflow's defaults`

// readInputs returns the inputs f gives. They all stay strings, unlike the
// fields of api, because GitHub converts them to the types the workflow has.
func (a *app) readInputs(f *workflowInputs) (map[string]string, error) {
	if f.json {
		return a.readJSONInputs()
	}
	inputs := map[string]string{}
	for i, kv := range append(f.rawFields, f.fields...) {
		key, value, err := cutField(kv)
		if err != nil {
			return nil, err
		}
		if name, ok := strings.CutPrefix(value, "@"); ok && i >= len(f.rawFields) {
			if value, err = a.readFile(name); err != nil {
				return nil, err
			}
		}
		inputs[key] = value
	}
	return inputs, nil
}

// readJSONInputs refuses an empty stdin and null. gh runs the workflow with
// its defaults then, even when that is all a failed command piped in.
func (a *app) readJSONInputs() (map[string]string, error) {
	if a.io.Interactive {
		return nil, output.UsageError("--json reads the workflow's inputs from stdin, which is a terminal", jsonInputsHint)
	}
	data, err := a.readFile("-")
	if err != nil {
		return nil, err
	}
	var inputs map[string]string
	err = json.Unmarshal([]byte(data), &inputs)
	if err == nil && inputs == nil {
		err = errors.New("got null")
	}
	if err != nil {
		return nil, output.UsageError("--json could not read the workflow's inputs from stdin: "+err.Error(), jsonInputsHint)
	}
	return inputs, nil
}
