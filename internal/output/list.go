package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/itchyny/gojq"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// IO is where a command reads and writes. Interactive reports whether stdin
// is a terminal, the only case in which a command may ask a question.
type IO struct {
	In          io.Reader
	Out, Err    io.Writer
	Interactive bool
}

func System() IO {
	return IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Interactive: term.IsTerminal(int(os.Stdin.Fd()))}
}

// Field is one named value of a result of type T. Table fields are the
// columns of the human table.
type Field[T any] struct {
	Name  string
	Get   func(T) any
	Table bool
}

// List prints rows of T as a table, or with --json as a JSON array of the
// selected fields, filtered by --jq.
type List[T any] struct {
	fields []Field[T]
	json   jsonFlag
	jq     jqFlag
}

const allFields = "*"

// BindList adds --json and --jq to cmd, and sets cmd.PreRunE to reject --jq
// without --json.
func BindList[T any](cmd *cobra.Command, fields []Field[T]) *List[T] {
	l := &List[T]{fields: fields}
	for _, f := range fields {
		l.json.known = append(l.json.known, f.Name)
	}
	cmd.Flags().VarPF(&l.json, "json", "", "Output JSON with the comma-separated `fields`, or all fields when none are given").NoOptDefVal = allFields
	cmd.Flags().Var(&l.jq, "jq", "Filter JSON output with a jq `expression`")
	cmd.PreRunE = func(*cobra.Command, []string) error {
		if l.jq.query != nil && !l.json.set {
			return UsageError("--jq requires --json", "add --json before --jq")
		}
		return nil
	}
	return l
}

func (l *List[T]) Print(io IO, rows []T) error {
	if !l.json.set {
		return table(io.Out, l.fields, rows)
	}
	var fields []Field[T]
	for _, f := range l.fields {
		if l.json.selected == nil || slices.Contains(l.json.selected, f.Name) {
			fields = append(fields, f)
		}
	}
	b := []byte{'['}
	for i, row := range rows {
		if i > 0 {
			b = append(b, ',')
		}
		members := make([]member, len(fields))
		for j, f := range fields {
			members[j] = member{f.Name, f.Get(row)}
		}
		var err error
		if b, err = appendObject(b, members); err != nil {
			return err
		}
	}
	b = append(b, ']')
	if l.jq.query == nil {
		_, err := fmt.Fprintf(io.Out, "%s\n", b)
		return err
	}
	return runJQ(io.Out, l.jq.query, b)
}

func table[T any](w io.Writer, fields []Field[T], rows []T) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	var header []string
	for _, f := range fields {
		if f.Table {
			header = append(header, strings.ToUpper(f.Name))
		}
	}
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, row := range rows {
		var cells []string
		for _, f := range fields {
			if f.Table {
				cells = append(cells, fmt.Sprint(f.Get(row)))
			}
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

func runJQ(w io.Writer, q *gojq.Query, data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return err
	}
	iter := q.Run(v)
	for {
		r, ok := iter.Next()
		if !ok {
			return nil
		}
		if err, ok := r.(error); ok {
			if halt, ok := errors.AsType[*gojq.HaltError](err); ok && halt.Value() == nil {
				return nil
			}
			return UsageError("jq: "+err.Error(), "")
		}
		if s, ok := r.(string); ok {
			fmt.Fprintln(w, s)
			continue
		}
		b, err := gojq.Marshal(r)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "%s\n", b)
	}
}

type jsonFlag struct {
	known    []string
	selected []string
	set      bool
}

func (f *jsonFlag) Type() string   { return "fields" }
func (f *jsonFlag) String() string { return strings.Join(f.selected, ",") }

func (f *jsonFlag) Set(s string) error {
	f.set, f.selected = true, nil
	if s == allFields {
		return nil
	}
	for name := range strings.SplitSeq(s, ",") {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		if !slices.Contains(f.known, name) {
			e := UsageError(fmt.Sprintf("unknown JSON field %q", name), "available fields: "+strings.Join(f.known, ", "))
			e.Extra = map[string]any{"available_fields": f.known}
			return e
		}
		f.selected = append(f.selected, name)
	}
	return nil
}

type jqFlag struct {
	expr  string
	query *gojq.Query
}

func (f *jqFlag) Type() string   { return "expression" }
func (f *jqFlag) String() string { return f.expr }

func (f *jqFlag) Set(s string) (err error) {
	f.expr = s
	f.query, err = gojq.Parse(s)
	return err
}

// JSONArgs rewrites "--json a,b" to "--json=a,b" for cmd. pflag cannot,
// because a bare --json is allowed too. The argument after --json is its value
// when it is not a flag and every item in it is a field of cmd, or when cmd
// would reject it as a positional argument anyway. Otherwise it stays
// positional, so "pr view --json 123" keeps 123.
func JSONArgs(cmd *cobra.Command, args []string) []string {
	f := cmd.Flags().Lookup("json")
	if f == nil {
		return args
	}
	known := f.Value.(*jsonFlag).known
	args = slices.Clone(args)
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--" {
			break
		}
		next := args[i+1]
		if args[i] != "--json" || strings.HasPrefix(next, "-") {
			continue
		}
		allKnown := true
		for name := range strings.SplitSeq(next, ",") {
			allKnown = allKnown && slices.Contains(known, strings.TrimSpace(name))
		}
		if allKnown || cmd.ValidateArgs([]string{next}) != nil {
			args = slices.Replace(args, i, i+2, "--json="+next)
		}
	}
	return args
}

// WantsJSON reports whether args ask for JSON output, so that errors are
// printed as JSON too.
func WantsJSON(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--json" || strings.HasPrefix(a, "--json=") {
			return true
		}
	}
	return false
}

type member struct {
	key   string
	value any
}

// appendObject appends a JSON object with the members in order.
func appendObject(b []byte, members []member) ([]byte, error) {
	b = append(b, '{')
	for i, m := range members {
		if i > 0 {
			b = append(b, ',')
		}
		k, err := marshal(m.key)
		if err != nil {
			return nil, err
		}
		v, err := marshal(m.value)
		if err != nil {
			return nil, err
		}
		b = append(append(append(b, k...), ':'), v...)
	}
	return append(b, '}'), nil
}

func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
