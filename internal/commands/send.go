package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/audit"
	"github.com/kosuke9809/ghm/internal/output"
)

// request is one REST call that a command sends with send. Its header never
// prints.
type request struct {
	Method string      `json:"method"`
	Path   string      `json:"path"`
	Body   any         `json:"body,omitempty"`
	Header http.Header `json:"-"`
}

// send sends r through c and decodes the response into v. With --dry-run it
// only adds r to the plan, which execute prints. A write it sends makes
// execute add a.log to the audit log.
func (a *app) send(ctx context.Context, c *github.Client, r request, v any) (*github.Response, error) {
	if a.dryRun {
		a.plan = append(a.plan, r)
		return nil, nil
	}
	req, err := c.NewRequest(ctx, r.Method, r.Path, r.Body)
	if err != nil {
		return nil, err
	}
	for k, values := range r.Header {
		req.Header[k] = values
	}
	resp, err := c.Do(req, v)
	if r.Method != http.MethodGet {
		a.wrote = true
		if resp != nil && a.log.Result.Status == 0 {
			a.log.Result.Status = resp.StatusCode
		}
	}
	return resp, err
}

// printPlan prints the requests --dry-run held back, as
// {"operations":[...]} when asJSON is set.
func (a *app) printPlan(asJSON bool) error {
	plan := make([]request, len(a.plan))
	for i, r := range a.plan {
		plan[i] = r
		if !strings.Contains(r.Path, "://") {
			plan[i].Path = "/" + r.Path
		}
	}
	if asJSON {
		return writeJSON(a.io.Out, map[string][]request{"operations": plan}, "")
	}
	if len(plan) == 0 {
		fmt.Fprintln(a.io.Out, "nothing to send")
	}
	for _, r := range plan {
		fmt.Fprintln(a.io.Out, r.Method, r.Path)
		if r.Body != nil {
			if err := writeJSON(a.io.Out, r.Body, "  "); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeJSON(w io.Writer, v any, indent string) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	return enc.Encode(v)
}

// record adds the run to the audit log. A failure only warns, because the
// write it records has happened.
func (a *app) record(args []string, failure *output.Error) {
	a.log.Time, a.log.Command = time.Now(), args
	if failure != nil {
		a.log.Error = failure.Kind
	}
	if err := audit.Append(a.log); err != nil {
		fmt.Fprintf(a.io.Err, "warning: could not write the audit log: %v\n", err)
	}
}
