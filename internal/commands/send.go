package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/audit"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

// request is one API call that a command sends with send. Its header never
// prints.
type request struct {
	Method string      `json:"method"`
	Path   string      `json:"path"`
	Body   any         `json:"body,omitempty"`
	Header http.Header `json:"-"`
}

// errUnconfirmed is a bug in a command with asksLaterKey.
var errUnconfirmed = errors.New("refusing to write before the user confirmed it")

// rawBody is a request body sent as it is, such as api --input. It prints as
// JSON when it is JSON, and as a string otherwise.
type rawBody []byte

func (b rawBody) MarshalJSON() ([]byte, error) {
	if json.Valid(b) {
		return b, nil
	}
	return json.Marshal(string(b))
}

// send sends r through c and decodes the response into v. With --dry-run it
// only adds r to the plan, which execute prints. A write it sends makes
// execute add a.log to the audit log.
func (a *app) send(ctx context.Context, c *github.Client, r request, v any) (*github.Response, error) {
	if a.dryRun {
		if !strings.Contains(r.Path, "://") {
			r.Path = "/" + r.Path
		}
		a.plan = append(a.plan, r)
		return nil, nil
	}
	if a.unconfirmed && r.Method != http.MethodGet {
		return nil, errUnconfirmed
	}
	body := r.Body
	raw, isRaw := body.(rawBody)
	if isRaw {
		body = nil
	}
	req, err := c.NewRequest(ctx, r.Method, r.Path, body)
	if err != nil {
		return nil, err
	}
	if isRaw {
		req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		req.Header.Set("Content-Type", "application/json")
	}
	for k, values := range r.Header {
		req.Header[k] = values
	}
	resp, err := c.Do(req, v)
	if accepted, ok := errors.AsType[*github.AcceptedError](err); ok {
		err = decodeAccepted(accepted.Raw, v)
	}
	if r.Method != http.MethodGet {
		a.wrote = true
		if resp != nil && a.log.Result.Status == 0 {
			a.log.Result.Status = resp.StatusCode
		}
	}
	return resp, err
}

// decodeAccepted decodes the body of a 202, which go-github takes for an error
// and leaves undecoded, into v as Do does.
func decodeAccepted(body []byte, v any) error {
	if w, ok := v.(io.Writer); ok {
		_, err := w.Write(body)
		return err
	}
	if v == nil || len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	return json.Unmarshal(body, v)
}

// mutate sends a GraphQL mutation as send does, and decodes the response's
// data into data.
func (a *app) mutate(ctx context.Context, c *github.Client, query string, vars map[string]any, data any) error {
	var resp ghclient.GraphQLResponse
	r := request{Method: http.MethodPost, Path: "graphql", Body: map[string]any{"query": query, "variables": vars}}
	if _, err := a.send(ctx, c, r, &resp); err != nil || a.dryRun {
		return err
	}
	return resp.Decode(data)
}

func writeJSON(w io.Writer, v any, indent string) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	return enc.Encode(v)
}

// record adds the run to the audit log, without the values of -H/--header.
// A failure should only warn, because the write it records has happened.
func (a *app) record(failure *output.Error) error {
	a.log.Time, a.log.Command = time.Now(), withoutHeaders(a.argv)
	if failure != nil {
		a.log.Error = failure.Kind
	}
	return audit.Append(a.log)
}

func (a *app) warnUnlogged(err error) {
	if err != nil {
		fmt.Fprintf(a.io.Err, "warning: could not write the audit log: %v\n", err)
	}
}

func withoutHeaders(args []string) []string {
	const hidden = "[header]"
	out := slices.Clone(args)
	for i := 0; i < len(out); i++ {
		switch arg := out[i]; {
		case arg == "--":
			return out
		case (arg == "-H" || arg == "--header") && i+1 < len(out):
			i++
			out[i] = hidden
		case strings.HasPrefix(arg, "--header="):
			out[i] = "--header=" + hidden
		case strings.HasPrefix(arg, "-H") && arg != "-H":
			out[i] = "-H" + hidden
		}
	}
	return out
}
