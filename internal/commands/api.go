package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

type apiFlags struct {
	method, input              string
	rawFields, fields, headers []string
	paginate                   bool
}

func newAPI(a *app) *cobra.Command {
	var f apiFlags
	cmd := &cobra.Command{
		Use:   "api <endpoint>",
		Short: "Make an authenticated GitHub API request",
		Long: "Make a request to the GitHub REST API, or to the GraphQL API with the endpoint \"graphql\", " +
			"and print the response body. The endpoint is a path such as repos/{owner}/{repo}/issues, where " +
			"{owner}, {repo} and {branch} stand for the base repository and the current branch, or a URL on " +
			"api.github.com or uploads.github.com; ghm sends git's credential nowhere else, and --header cannot " +
			"set Authorization.\n\n" +
			"The method is GET, or POST when a field or --input is given. -f/--raw-field adds a string; " +
			"-F/--field also turns true, false, null and integers into JSON, reads @file or @- for stdin, " +
			"and fills in the placeholders. key[]=value adds to an array and key[sub]=value to an object. " +
			"For GET and with --input, the fields go in the query string; for graphql, every field but query " +
			"and operationName is a variable.\n\n" +
			"Without --method, a field or --input, the request only reads and runs as it is. Anything else " +
			"cannot be undone, so it needs --yes, or a yes at a terminal. An error status, or a GraphQL " +
			"response with errors, exits with ghm's exit code for it, after printing the body.",
		Example: "  ghm api repos/{owner}/{repo} --jq .full_name\n" +
			"  ghm api repos/{owner}/{repo}/pulls --paginate --jq '.[].number'\n" +
			"  ghm api repos/{owner}/{repo}/issues -f title=Bug -f 'labels[]=bug' --yes\n" +
			"  ghm api -X PATCH repos/{owner}/{repo}/issues/12 -F state=closed --dry-run\n" +
			"  ghm api graphql -f query='query($o:String!){repositoryOwner(login:$o){id}}' -F o='{owner}' --yes",
		Args: cobra.ExactArgs(1),
		Annotations: map[string]string{
			categoryKey:          categoryIrreversible,
			categoryUnflaggedKey: categoryRead,
			asksLaterKey:         "",
		},
	}
	jq := output.BindJQ(cmd)
	flags := cmd.Flags()
	flags.StringVarP(&f.method, "method", "X", "GET", "The HTTP method for the request")
	flags.StringArrayVarP(&f.rawFields, "raw-field", "f", nil, "Add a string parameter in `key=value` format")
	flags.StringArrayVarP(&f.fields, "field", "F", nil, "Add a typed parameter in `key=value` format (use \"@<path>\" or \"@-\" to read value from file or stdin)")
	flags.StringArrayVarP(&f.headers, "header", "H", nil, "Add a HTTP request header in `key:value` format")
	flags.BoolVar(&f.paginate, "paginate", false, "Make additional HTTP requests to fetch all pages of results")
	flags.StringVar(&f.input, "input", "", "The `file` to use as body for the HTTP request (use \"-\" to read from standard input)")
	for _, name := range []string{"method", "raw-field", "field", "input"} {
		_ = flags.SetAnnotation(name, categoryKey, []string{categoryIrreversible})
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return a.api(cmd.Context(), &f, cmd.Flags().Changed("method"), args[0], jq)
	}
	return cmd
}

func (a *app) api(ctx context.Context, f *apiFlags, methodGiven bool, endpoint string, jq *output.JQ) error {
	header, err := requestHeader(f.headers)
	if err != nil {
		return err
	}
	base, baseErr := repo.Base(ctx, a.repo)
	fill := func(s string) (string, error) { return fillPlaceholders(ctx, s, base, baseErr) }
	path, err := fill(strings.TrimPrefix(endpoint, "/"))
	if err != nil {
		return err
	}
	fields, err := a.parseFields(f, fill)
	if err != nil {
		return err
	}
	method := strings.ToUpper(f.method)
	if !methodGiven && (len(fields) > 0 || f.input != "") {
		method = http.MethodPost
	}
	var body any
	switch {
	case f.input != "":
		raw, err := a.readFile(f.input)
		if err != nil {
			return err
		}
		body, path = rawBody(raw), withQuery(path, fields)
	case method == http.MethodGet:
		path = withQuery(path, fields)
	case len(fields) > 0:
		if body, err = params(fields, path == "graphql"); err != nil {
			return err
		}
	}

	username := ""
	if baseErr == nil {
		username = account(ctx, base)
		a.log.Repo = base.String()
	}
	c, err := a.clientAs(ctx, username)
	if err != nil {
		return err
	}
	if err := checkHost(c, path); err != nil {
		return err
	}
	if f.paginate {
		if path == "graphql" {
			return output.UsageError("--paginate works only with REST endpoints", "page through GraphQL with its cursors")
		}
		if !strings.Contains(path, "per_page=") {
			path = withQuery(path, []apiField{{"per_page", 100}})
		}
	}
	a.log.Target = method + " " + path
	if err := a.consent(output.OneLine("Send "+a.log.Target+".") + cannotUndo); err != nil {
		return err
	}
	for {
		var out bytes.Buffer
		resp, err := a.send(ctx, c, request{Method: method, Path: path, Body: body, Header: header}, &out)
		if a.dryRun {
			return nil
		}
		if err != nil && resp != nil {
			_, _ = io.Copy(&out, resp.Body)
		}
		if printErr := a.printResponse(out.Bytes(), jq); err == nil {
			err = printErr
		}
		if err != nil {
			return err
		}
		if path == "graphql" {
			var gql struct{ Errors []ghclient.GraphQLErrorItem }
			if json.Unmarshal(out.Bytes(), &gql) == nil && len(gql.Errors) > 0 {
				return &ghclient.GraphQLError{Errors: gql.Errors}
			}
		}
		if a.log.Result.URL == "" {
			var created struct {
				HTMLURL string `json:"html_url"`
			}
			if json.Unmarshal(out.Bytes(), &created) == nil {
				a.log.Result.URL = created.HTMLURL
			}
		}
		next := nextPage(resp)
		if !f.paginate || next == "" {
			return nil
		}
		path, body = next, nil
	}
}

func requestHeader(headers []string) (http.Header, error) {
	h := http.Header{}
	for _, kv := range headers {
		k, v, ok := strings.Cut(kv, ":")
		k = strings.TrimSpace(k)
		switch {
		case !ok || k == "":
			return nil, output.UsageError(fmt.Sprintf("invalid --header %q", kv), "use key:value")
		case strings.EqualFold(k, "Authorization"):
			return nil, &output.Error{Code: output.Usage, Kind: "authorization_header",
				Message: "--header cannot set Authorization", Hint: "ghm sends the credential from git itself"}
		}
		h.Add(k, strings.TrimSpace(v))
	}
	return h, nil
}

var placeholder = regexp.MustCompile(`\{(owner|repo|branch)\}`)

// fillPlaceholders replaces {owner} and {repo} with base's, which baseErr
// says could not be found, and {branch} with the current branch.
func fillPlaceholders(ctx context.Context, s string, base repo.Repo, baseErr error) (string, error) {
	var err error
	filled := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		var value string
		switch m {
		case "{owner}", "{repo}":
			value, err = base.Owner, baseErr
			if m == "{repo}" {
				value = base.Name
			}
		case "{branch}":
			value, err = repo.CurrentBranch(ctx)
		}
		return value
	})
	return filled, err
}

// apiField is one -f or -F parameter. Its value is a string, or with -F an
// int, bool or nil.
type apiField struct {
	key   string
	value any
}

// parseFields reads -f as strings and -F with gh's conversions, in that
// order.
func (a *app) parseFields(f *apiFlags, fill func(string) (string, error)) ([]apiField, error) {
	var fields []apiField
	for i, kv := range append(f.rawFields, f.fields...) {
		key, value, err := cutField(kv)
		if err != nil {
			return nil, err
		}
		field := apiField{key, value}
		if i >= len(f.rawFields) {
			if field.value, err = a.typedValue(value, fill); err != nil {
				return nil, err
			}
		}
		fields = append(fields, field)
	}
	return fields, nil
}

func cutField(kv string) (key, value string, err error) {
	key, value, ok := strings.Cut(kv, "=")
	if !ok || key == "" {
		return "", "", output.UsageError(fmt.Sprintf("field %q needs a value after =", kv), "use key=value")
	}
	return key, value, nil
}

func (a *app) typedValue(v string, fill func(string) (string, error)) (any, error) {
	if name, ok := strings.CutPrefix(v, "@"); ok {
		return a.readFile(name)
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n, nil
	}
	switch v {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	return fill(v)
}

func withQuery(path string, fields []apiField) string {
	if len(fields) == 0 {
		return path
	}
	q := url.Values{}
	for _, f := range fields {
		value := ""
		if f.value != nil {
			value = fmt.Sprint(f.value)
		}
		q.Add(f.key, value)
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + q.Encode()
}

// params is the JSON body the fields make, where key[] adds to an array and
// key[sub] sets a member of an object. For GraphQL, the fields other than
// query and operationName are its variables.
func params(fields []apiField, graphQL bool) (map[string]any, error) {
	body, vars := map[string]any{}, map[string]any{}
	for _, f := range fields {
		target := body
		if graphQL && f.key != "query" && f.key != "operationName" {
			target = vars
		}
		name, rest, _ := strings.Cut(f.key, "[")
		path := []string{name}
		for rest != "" {
			segment, after, ok := strings.Cut(rest, "]")
			if !ok || (after != "" && after[0] != '[') {
				return nil, output.UsageError(fmt.Sprintf("invalid field key %q", f.key), "use key, key[] or key[sub]")
			}
			path, rest = append(path, segment), strings.TrimPrefix(after, "[")
		}
		value, err := put(target[name], path[1:], f.value)
		if err != nil {
			return nil, output.UsageError(fmt.Sprintf("field %q: %v", f.key, err), "")
		}
		target[name] = value
	}
	if graphQL && len(vars) > 0 {
		body["variables"] = vars
	}
	return body, nil
}

// put sets value at path inside node, where "" appends to an array.
func put(node any, path []string, value any) (any, error) {
	if len(path) == 0 {
		return value, nil
	}
	if path[0] == "" {
		array, ok := node.([]any)
		if node != nil && !ok || len(path) > 1 {
			return nil, errors.New("[] must come last, on an array")
		}
		return append(array, value), nil
	}
	object, ok := node.(map[string]any)
	if node != nil && !ok {
		return nil, errors.New("not an object")
	}
	if object == nil {
		object = map[string]any{}
	}
	child, err := put(object[path[0]], path[1:], value)
	object[path[0]] = child
	return object, err
}

// checkHost refuses a URL outside the client's API and upload hosts before
// anything is sent.
func checkHost(c *github.Client, path string) error {
	if !strings.Contains(path, "://") {
		return nil
	}
	u, err := url.Parse(path)
	if err != nil {
		return output.UsageError(err.Error(), "")
	}
	for _, allowed := range []string{c.BaseURL(), c.UploadURL()} {
		if a, err := url.Parse(allowed); err == nil && strings.EqualFold(a.Scheme+"://"+a.Host, u.Scheme+"://"+u.Host) {
			return nil
		}
	}
	return &output.Error{Code: output.Usage, Kind: "disallowed_host",
		Message: fmt.Sprintf("ghm sends git's credential only to the GitHub API, not to %s", u.Host),
		Hint:    "pass a path such as repos/OWNER/REPO, or a URL on api.github.com or uploads.github.com"}
}

// printResponse prints a response body as gh does: filtered by --jq,
// indented for a terminal, else as it came.
func (a *app) printResponse(body []byte, jq *output.JQ) error {
	switch {
	case len(body) == 0:
		return nil
	case jq.Set():
		return jq.Write(a.io.Out, body)
	case a.io.Terminal && json.Valid(body):
		var b bytes.Buffer
		_ = json.Indent(&b, body, "", "  ")
		b.WriteByte('\n')
		_, err := a.io.Out.Write(b.Bytes())
		return err
	}
	_, err := a.io.Out.Write(body)
	return err
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func nextPage(resp *github.Response) string {
	if resp == nil {
		return ""
	}
	if m := nextLink.FindStringSubmatch(resp.Header.Get("Link")); m != nil {
		return m[1]
	}
	return ""
}
