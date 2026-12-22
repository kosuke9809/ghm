package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/itchyny/gojq"
	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// IO is where a command reads and writes. Interactive reports whether stdin
// is a terminal, the only case in which a command may ask a question.
// Terminal and ErrTerminal report whether Out and Err are.
type IO struct {
	In                                 io.Reader
	Out, Err                           io.Writer
	Interactive, Terminal, ErrTerminal bool
	// ErrSize is the size that Err has now, and nil when Err cannot be redrawn:
	// it is no terminal, or TERM says that it is a dumb one.
	ErrSize func() (width, height int, ok bool)
}

func System() IO {
	io := IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr,
		Interactive: term.IsTerminal(int(os.Stdin.Fd())), Terminal: term.IsTerminal(int(os.Stdout.Fd())),
		ErrTerminal: term.IsTerminal(int(os.Stderr.Fd()))}
	if name := os.Getenv("TERM"); io.ErrTerminal && name != "" && name != "dumb" {
		io.ErrSize = func() (width, height int, ok bool) {
			width, height, err := term.GetSize(int(os.Stderr.Fd()))
			return width, height, err == nil && width > 0 && height > 0
		}
	}
	return io
}

// Field is one named value of a result of type T. Table fields are what a
// person sees: the columns of a list's table, or the lines of one object.
type Field[T any] struct {
	Name  string
	Get   func(T) any
	Table bool
}

// format is what List and Object share: the fields, and the --json and --jq
// flags that select and filter them.
type format[T any] struct {
	fields []Field[T]
	json   jsonFlag
	jq     jqFlag
}

const allFields = "*"

// bind adds --json and --jq to cmd, and sets cmd.PreRunE to reject --jq
// without --json.
func (f *format[T]) bind(cmd *cobra.Command) {
	for _, field := range f.fields {
		f.json.known = append(f.json.known, field.Name)
	}
	cmd.Flags().VarPF(&f.json, "json", "", "Output JSON with the comma-separated `fields`, or all fields when none are given").NoOptDefVal = allFields
	cmd.Flags().Var(&f.jq, "jq", "Filter JSON output with a jq `expression`")
	cmd.PreRunE = func(*cobra.Command, []string) error {
		if f.jq.query != nil && !f.json.set {
			return UsageError("--jq requires --json", "add --json before --jq")
		}
		return nil
	}
}

// JSON reports whether --json was given.
func (f *format[T]) JSON() bool { return f.json.set }

func (f *format[T]) appendObject(b []byte, v T) ([]byte, error) {
	var members []member
	for _, field := range f.fields {
		if f.json.selected == nil || slices.Contains(f.json.selected, field.Name) {
			members = append(members, member{field.Name, field.Get(v)})
		}
	}
	return appendObject(b, members)
}

func (f *format[T]) write(w io.Writer, b []byte) error {
	if f.jq.query == nil {
		_, err := fmt.Fprintf(w, "%s\n", b)
		return err
	}
	return runJQ(w, f.jq.query, b)
}

// List prints rows of T as a table, or with --json as a JSON array of the
// selected fields, filtered by --jq.
type List[T any] struct{ format[T] }

func BindList[T any](cmd *cobra.Command, fields []Field[T]) *List[T] {
	l := &List[T]{format[T]{fields: fields}}
	l.bind(cmd)
	l.json.list = true
	return l
}

func (l *List[T]) Print(io IO, rows []T) error {
	if !l.json.set {
		return Table(io, l.fields, rows)
	}
	b := []byte{'['}
	for i, row := range rows {
		if i > 0 {
			b = append(b, ',')
		}
		var err error
		if b, err = l.appendObject(b, row); err != nil {
			return err
		}
	}
	return l.write(io.Out, append(b, ']'))
}

// Object prints one value of T as "name:<TAB>value" lines of its table
// fields, or with --json as a JSON object of the selected fields, filtered by
// --jq.
type Object[T any] struct{ format[T] }

func BindObject[T any](cmd *cobra.Command, fields []Field[T]) *Object[T] {
	o := &Object[T]{format[T]{fields: fields}}
	o.bind(cmd)
	return o
}

// BindJSON is BindObject for output that is JSON with or without --json.
func BindJSON[T any](cmd *cobra.Command, fields []Field[T]) *Object[T] {
	o := BindObject(cmd, fields)
	o.json.set = true
	return o
}

// JSONFields are the fields that cmd's --json takes, and list reports
// whether it prints an array of them. ok is false when cmd has no such flag.
func JSONFields(cmd *cobra.Command) (fields []string, list, ok bool) {
	f := cmd.Flags().Lookup("json")
	if f == nil {
		return nil, false, false
	}
	j, ok := f.Value.(*jsonFlag)
	if !ok {
		return nil, false, false
	}
	return j.known, j.list, true
}

// BindHelpJSON gives cmd the --json and --jq it lacks, so that --help --json
// and --jq parse on every command.
func BindHelpJSON(cmd *cobra.Command) {
	if cmd.Flags().Lookup("json") == nil {
		cmd.Flags().VarPF(&jsonFlag{}, "json", "", "").NoOptDefVal = allFields
	}
	if cmd.Flags().Lookup("jq") == nil {
		cmd.Flags().Var(&jqFlag{}, "jq", "")
	}
}

// PrintJSON prints every field of v as JSON, filtered by cmd's --jq when it
// was given.
func PrintJSON[T any](io IO, cmd *cobra.Command, fields []Field[T], v T) error {
	o := &Object[T]{format[T]{fields: fields, json: jsonFlag{set: true}}}
	if f := cmd.Flags().Lookup("jq"); f != nil {
		if jq, ok := f.Value.(*jqFlag); ok {
			o.jq = *jq
		}
	}
	return o.Print(io, v)
}

func (o *Object[T]) Print(io IO, v T) error {
	if !o.json.set {
		PrintFields(io.Out, o.fields, v)
		return nil
	}
	b, err := o.appendObject(nil, v)
	if err != nil {
		return err
	}
	return o.write(io.Out, b)
}

// PrintFields prints v as "name:<TAB>value" lines of its table fields.
func PrintFields[T any](w io.Writer, fields []Field[T], v T) {
	for _, f := range fields {
		if f.Table {
			fmt.Fprintf(w, "%s:\t%s\n", f.Name, text(f.Get(v)))
		}
	}
}

// Table prints the table fields of rows as aligned columns under a header.
func Table[T any](io IO, fields []Field[T], rows []T) error {
	var lines [][]string
	var header []string
	for _, f := range fields {
		if f.Table {
			header = append(header, strings.ToUpper(f.Name))
		}
	}
	lines = append(lines, header)
	for _, row := range rows {
		var cells []string
		for _, f := range fields {
			if f.Table {
				cells = append(cells, text(f.Get(row)))
			}
		}
		lines = append(lines, cells)
	}
	if io.Terminal {
		return alignColumns(io.Out, lines)
	}
	tw := tabwriter.NewWriter(io.Out, 0, 0, 2, ' ', 0)
	for _, cells := range lines {
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

// alignColumns is tabwriter for a terminal, where a Japanese character or an
// emoji takes two columns. tabwriter counts it as one, and scripts may rely on
// the spaces that gives, so only a terminal gets this.
func alignColumns(w io.Writer, lines [][]string) error {
	widths := make([]int, len(lines[0]))
	for _, cells := range lines {
		for i, cell := range cells {
			widths[i] = max(widths[i], runewidth.StringWidth(cell))
		}
	}
	var b strings.Builder
	for _, cells := range lines {
		for i, cell := range cells {
			if i == len(cells)-1 {
				b.WriteString(cell)
				break
			}
			b.WriteString(runewidth.FillRight(cell, widths[i]+2))
		}
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// text is v for a person to read: a nil pointer is empty, a pointer shows
// what it points to, and text stops at its first line. Control characters
// become spaces, because a tab would split a column and an escape sequence in
// someone else's text would reach the terminal.
func text(v any) string {
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ""
		}
		v = rv.Elem().Interface()
	}
	s, _, cut := strings.Cut(fmt.Sprint(v), "\n")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.TrimSuffix(s, "\r"))
	if cut {
		s += " …"
	}
	return s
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
	// list is set when the output is an array of objects.
	list bool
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

// JQ is a --jq flag on its own, for output that is JSON already.
type JQ struct{ flag jqFlag }

func BindJQ(cmd *cobra.Command) *JQ {
	j := &JQ{}
	cmd.Flags().Var(&j.flag, "jq", "Filter JSON output with a jq `expression`")
	return j
}

// Set reports whether --jq was given.
func (j *JQ) Set() bool { return j.flag.query != nil }

// Write writes the jq expression's results for the JSON data.
func (j *JQ) Write(w io.Writer, data []byte) error { return runJQ(w, j.flag.query, data) }

// JSONArgs rewrites "--json a,b" to "--json=a,b" for cmd. pflag cannot,
// because a bare --json is allowed too. The argument after --json is its value
// when it is not a flag and any item in it is a field of cmd, or when cmd
// would reject it as a positional argument anyway. Otherwise it stays
// positional, so "pr view --json 123" keeps 123. The --json of workflow run
// takes no fields, so its arguments stay as they are.
func JSONArgs(cmd *cobra.Command, args []string) []string {
	f := cmd.Flags().Lookup("json")
	if f == nil {
		return args
	}
	fields, ok := f.Value.(*jsonFlag)
	if !ok {
		return args
	}
	known := fields.known
	args = slices.Clone(args)
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--" {
			break
		}
		next := args[i+1]
		if args[i] != "--json" || strings.HasPrefix(next, "-") {
			continue
		}
		isField := func(name string) bool { return slices.Contains(known, strings.TrimSpace(name)) }
		if slices.ContainsFunc(strings.Split(next, ","), isField) || cmd.ValidateArgs([]string{next}) != nil {
			args = slices.Replace(args, i, i+2, "--json="+next)
		}
	}
	return args
}

// WantsJSON reports whether args have --json, so that errors and --dry-run
// plans are printed as JSON. That holds for workflow run too, whose --json
// reads its inputs.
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
