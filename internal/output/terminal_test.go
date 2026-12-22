package output_test

import (
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func TestVisibleShowsWhatWouldControlATerminal(t *testing.T) {
	for _, tt := range []struct{ name, in, want string }{
		{"clipboard", "\x1b]52;c;ZXZpbA==\x07", "^[]52;c;ZXZpbA==^G"},
		{"cursor", "a\x1b[1A\x1b[2Kb", "a^[[1A^[[2Kb"},
		{"C1", "\u009b2J", `\u009b2J`},
		{"write over the line", "real\rfake", "real^Mfake"},
		{"line ends and tabs", "a\r\nb\tc\n", "a\r\nb\tc\n"},
		{"bidirectional", "a\u202eb\u2066c", `a\u202eb\u2066c`},
		{"delete", "a\x7f", "a^?"},
		{"emoji and Japanese", "👩‍💻 日本語", "👩‍💻 日本語"},
		{"not UTF-8", "a\x9bb", "a\uFFFDb"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := output.Visible(tt.in); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGuardedTerminalShowsJSONWithTheSameValue(t *testing.T) {
	want := "\u009b\u202e\x1b"
	doc, _ := json.Marshal(want)

	var got string
	if err := json.Unmarshal([]byte(output.Visible(string(doc))), &got); err != nil || got != want {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestGuardLeavesWhatIsNoTerminalAlone(t *testing.T) {
	var out, errOut bytes.Buffer
	streams := output.IO{Out: &out, Err: &errOut, ErrTerminal: true}.Guard()

	_, _ = io.WriteString(streams.Out, "\x1b[2J")
	_, _ = io.WriteString(streams.Err, "\x1b[2J")

	if out.String() != "\x1b[2J" || errOut.String() != "^[[2J" {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}

func TestGuardKeepsACharacterThatTwoWritesShare(t *testing.T) {
	var out bytes.Buffer
	w := output.IO{Out: &out, Terminal: true}.Guard().Out

	for _, b := range []byte("日\u009b本") {
		if n, err := w.Write([]byte{b}); n != 1 || err != nil {
			t.Fatalf("got %d, %v", n, err)
		}
	}

	if want := `日\u009b本`; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}
