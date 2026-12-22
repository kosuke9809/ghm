package output

import "strings"

// outcomes are the fields that a terminal shows in color.
var outcomes = []string{"state", "bucket", "status", "conclusion", "ok"}

const (
	red     = "31"
	green   = "32"
	yellow  = "33"
	magenta = "35"
)

// The basic colors are those that a person has chosen for the terminal. A word
// that is in none of them, such as skipped, keeps the color of text.
var colors = map[string]string{
	"pass": green, "passed": green, "success": green, "open": green, "approved": green, "mergeable": green, "reviewed": green, "true": green,
	"fail": red, "failed": red, "failure": red, "cancel": red, "cancelled": red, "timed_out": red, "startup_failure": red,
	"changes_requested": red, "conflict": red, "ci_failed": red, "false": red,
	"pending": yellow, "queued": yellow, "in_progress": yellow, "waiting": yellow, "requested": yellow, "action_required": yellow,
	"merged": magenta,
}

// Paint is word in the color of the outcome it names. The word itself stays, so
// that nothing is told by color alone. Print it to a terminal that shows colors
// only, through Raw.
func Paint(word string) string {
	c, ok := colors[strings.ToLower(strings.TrimSpace(word))]
	if !ok {
		return word
	}
	return "\x1b[" + c + "m" + word + "\x1b[39m"
}
