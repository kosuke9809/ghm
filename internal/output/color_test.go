package output_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

type outcome struct{ name, state string }

var outcomeFields = []output.Field[outcome]{
	{Name: "state", Table: true, Get: func(o outcome) any { return o.state }},
	{Name: "name", Table: true, Get: func(o outcome) any { return o.name }},
}

func TestAnOutcomeIsColoredOnlyWhereColorsShow(t *testing.T) {
	rows := []outcome{{"failed", "FAILURE"}, {"b", "SKIPPED"}, {"c", "success"}}
	print := func(io output.IO) (table, object string) {
		var out bytes.Buffer
		io.Out = &out
		if err := output.Table(io.Guard(), outcomeFields, rows, ""); err != nil {
			t.Fatal(err)
		}
		table = out.String()
		out.Reset()
		cmd := &cobra.Command{Use: "x"}
		if err := output.BindObject(cmd, outcomeFields).Print(io.Guard(), rows[0]); err != nil {
			t.Fatal(err)
		}
		return table, out.String()
	}

	table, object := print(output.IO{Terminal: true, Color: true})
	plainTable, plainObject := print(output.IO{Terminal: true})

	want := "STATE    NAME\n\x1b[31mFAILURE\x1b[39m  failed\nSKIPPED  b\n\x1b[32msuccess\x1b[39m  c\n"
	if table != want || object != "state:\t\x1b[31mFAILURE\x1b[39m\nname:\tfailed\n" {
		t.Errorf("in color:\n%q\n%q", table, object)
	}
	unpaint := strings.NewReplacer("\x1b[31m", "", "\x1b[32m", "", "\x1b[39m", "")
	if plainTable != unpaint.Replace(table) || plainObject != unpaint.Replace(object) {
		t.Errorf("without color:\n%q\n%q", plainTable, plainObject)
	}
}

func TestAHostileOutcomeStaysVisibleInColor(t *testing.T) {
	var out bytes.Buffer
	io := output.IO{Out: &out, Terminal: true, Color: true}.Guard()

	if err := output.Table(io, outcomeFields, []outcome{{"\u202eevil", "\x1b]52;c;x\x07"}}, ""); err != nil {
		t.Fatal(err)
	}

	if got := out.String(); strings.ContainsAny(got, "\x1b\x07\u202e") || !strings.Contains(got, `\u202eevil`) {
		t.Errorf("got %q", got)
	}
}
