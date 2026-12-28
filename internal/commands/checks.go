package commands

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// checkContext is a check run or a commit status of a pull request's head
// commit, queried with checkContextFields where $number is the pull request.
type checkContext struct {
	TypeName    string `json:"__typename"`
	Name        string
	Status      string
	Conclusion  string
	StartedAt   time.Time
	CompletedAt time.Time
	DetailsURL  string
	CheckSuite  struct {
		WorkflowRun struct {
			Event    string
			Workflow struct{ Name string }
		}
	}
	Context     string
	State       string
	TargetURL   string
	Description string
	CreatedAt   time.Time
	IsRequired  bool
}

const checkContextFields = `__typename ` +
	`...on CheckRun{name status conclusion startedAt completedAt detailsUrl checkSuite{workflowRun{event workflow{name}}} isRequired(pullRequestNumber:$number)} ` +
	`...on StatusContext{context state targetUrl description createdAt isRequired(pullRequestNumber:$number)}`

// rollup is statusCheckRollup as gh prints it.
func rollup(contexts []checkContext) []map[string]any {
	out := []map[string]any{}
	for _, c := range contexts {
		if c.TypeName == "CheckRun" {
			out = append(out, map[string]any{
				"__typename": c.TypeName, "name": c.Name, "workflowName": c.CheckSuite.WorkflowRun.Workflow.Name,
				"status": c.Status, "conclusion": c.Conclusion, "startedAt": c.StartedAt, "completedAt": c.CompletedAt, "detailsUrl": c.DetailsURL,
			})
			continue
		}
		out = append(out, map[string]any{
			"__typename": c.TypeName, "context": c.Context, "state": c.State, "targetUrl": c.TargetURL, "startedAt": c.CreatedAt,
		})
	}
	return out
}

// key is the same for every run of one check.
func (c checkContext) key() string {
	if c.Context != "" {
		return "status " + c.Context
	}
	run := c.CheckSuite.WorkflowRun
	return strings.Join([]string{"run", c.Name, run.Workflow.Name, run.Event}, " ")
}

// ciCheck is one row of gh pr checks.
type ciCheck struct {
	Name, State, Bucket, Link, Workflow, Description, Event string
	StartedAt, CompletedAt                                  time.Time
}

// fullName is c's name after that of its workflow, if it has one.
func (c ciCheck) fullName() string { return strings.TrimPrefix(c.Workflow+" / "+c.Name, " / ") }

// buckets sorts a check's state as gh pr checks does. Any other state, such
// as QUEUED, IN_PROGRESS or EXPECTED, is pending.
var buckets = map[string]string{
	"SUCCESS":         "pass",
	"SKIPPED":         "skipping",
	"NEUTRAL":         "skipping",
	"CANCELLED":       "cancel",
	"ERROR":           "fail",
	"FAILURE":         "fail",
	"TIMED_OUT":       "fail",
	"ACTION_REQUIRED": "fail",
	"STARTUP_FAILURE": "fail",
}

var bucketOrder = []string{"pass", "fail", "cancel", "pending", "skipping"}

// ciChecks turns contexts into gh pr checks rows. Like gh, it keeps only the
// latest run of a check that ran more than once, and with requiredOnly drops
// the checks that branch protection does not require.
func ciChecks(contexts []checkContext, requiredOnly bool) []ciCheck {
	latest := slices.Clone(contexts)
	slices.SortStableFunc(latest, func(a, b checkContext) int { return b.StartedAt.Compare(a.StartedAt) })
	seen := map[string]bool{}
	rows := []ciCheck{}
	for _, c := range latest {
		run := c.CheckSuite.WorkflowRun
		if seen[c.key()] {
			continue
		}
		seen[c.key()] = true
		if requiredOnly && !c.IsRequired {
			continue
		}
		state := c.State
		if state == "" {
			state = c.Status
			if c.Status == "COMPLETED" {
				state = c.Conclusion
			}
		}
		bucket, ok := buckets[state]
		if !ok {
			bucket = "pending"
		}
		rows = append(rows, ciCheck{
			Name: cmp.Or(c.Name, c.Context), State: state, Bucket: bucket, Link: cmp.Or(c.DetailsURL, c.TargetURL),
			Workflow: run.Workflow.Name, Description: c.Description, Event: run.Event,
			StartedAt: c.StartedAt, CompletedAt: c.CompletedAt,
		})
	}
	return rows
}

// ciState is what the checks of a commit add up to.
type ciState string

const (
	ciNone    ciState = "none"
	ciPending ciState = "pending"
	ciPassed  ciState = "passed"
	ciFailed  ciState = "failed"
	// ciConflict means GitHub starts no CI, so there is nothing to wait for.
	ciConflict ciState = "conflict"
)

// finished reports whether CI ran and said how it ended.
func (s ciState) finished() bool { return s == ciPassed || s == ciFailed }

// stateOf judges rows. One failure or cancellation fails them all, even
// while others are pending.
func stateOf(rows []ciCheck) ciState {
	counts := countBuckets(rows)
	switch {
	case counts["fail"]+counts["cancel"] > 0:
		return ciFailed
	case counts["pending"] > 0:
		return ciPending
	case len(rows) == 0:
		return ciNone
	}
	return ciPassed
}

func countBuckets(rows []ciCheck) map[string]int {
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.Bucket]++
	}
	return counts
}

// summary counts rows by bucket, such as "3 pass, 1 pending", or says none.
func summary(rows []ciCheck) string {
	counts := countBuckets(rows)
	var parts []string
	for _, b := range bucketOrder {
		if n := counts[b]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, b))
		}
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}
