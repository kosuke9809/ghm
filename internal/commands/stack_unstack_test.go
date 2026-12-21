package commands_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/stack"
)

// unstackLab is a clone on b of stack #20, main ← a ← b, which GitHub
// unstacks with the route given.
func unstackLab(t *testing.T, unstack route) *stackLab {
	t.Helper()
	l := newStackLab(t, map[string]route{"POST /repos/o/r/stacks/{n}/unstack": unstack})
	gitOut(t, "switch", "-q", "-c", "a")
	gitOut(t, "switch", "-q", "-c", "b")
	l.writeStacks(stack.Stack{Number: 20, Trunk: "main", Branches: []stack.Branch{{Name: "a", PullRequest: 11}, {Name: "b", PullRequest: 12}}})
	return l
}

func TestStackUnstackUnstacksOnGitHubAndForgetsTheStack(t *testing.T) {
	l := unstackLab(t, reply(204, ""))

	got := l.ok("unstack", "--yes")

	if got["number"] != 20.0 || fmt.Sprint(got["branches"]) != "[a b]" || fmt.Sprint(got["remaining"]) != "[]" {
		t.Errorf("got %v", got)
	}
	if writes := l.api.Writes(); fmt.Sprint(writes) != "[POST /repos/o/r/stacks/20/unstack]" {
		t.Errorf("writes %v", writes)
	}
	if c, _ := l.api.Find("POST", "/repos/o/r/stacks/20/unstack"); c.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
		t.Errorf("API version %q", c.Header.Get("X-GitHub-Api-Version"))
	}
	if len(l.stacks()) != 0 || currentBranchOf(t) != "b" || rev(t, "refs/heads/a") == "" {
		t.Errorf("stacks %+v on %s; want none, and the branches as they were", l.stacks(), currentBranchOf(t))
	}
}

func TestStackUnstackSaysWhatGitHubKeeps(t *testing.T) {
	l := unstackLab(t, reply(200, stackJSON(20, "main", stackEntry{11, "a", true})))

	got := l.run("unstack", "--yes")

	if want := "unstacked #20 on GitHub, which keeps [11], merged or queued\nforgot the local stack of a, b\n"; got.code != output.OK || got.stdout != want {
		t.Errorf("exit %d, stdout %q, want %q", got.code, got.stdout, want)
	}
}

func TestStackUnstackNeedsConsent(t *testing.T) {
	l := unstackLab(t, reply(204, ""))

	l.refused(output.Usage, "confirmation_required", "unstack")

	got := run(t, opts{api: l.api.Server, clock: l.clock, interactive: true, stdin: "n\n"}, "stack", "unstack")
	if got.code != output.Usage || !strings.Contains(got.stderr, "Unstack stack #20 on GitHub, and forget the local stack main ← a ← b. Continue? [y/N]") {
		t.Errorf("exit %d, stderr %q", got.code, got.stderr)
	}
	if len(l.api.Writes()) != 0 || len(l.stacks()) != 1 {
		t.Fatalf("unstacked without consent: %v", l.api.Writes())
	}

	got = run(t, opts{api: l.api.Server, clock: l.clock, interactive: true, stdin: "y\n"}, "stack", "unstack")
	if got.code != output.OK || len(l.stacks()) != 0 {
		t.Errorf("exit %d %s, stacks %+v", got.code, got.stderr, l.stacks())
	}
}

func TestStackUnstackLocalLeavesGitHubAlone(t *testing.T) {
	l := unstackLab(t, reply(500, ""))

	got := l.ok("unstack", "--local")

	if fmt.Sprint(got["branches"]) != "[a b]" || got["remaining"] != nil || len(l.stacks()) != 0 || len(l.api.Calls()) != 0 {
		t.Errorf("got %v, stacks %+v, calls %v", got, l.stacks(), l.api.Calls())
	}
	l.refused(output.NotFound, "not_found", "unstack", "20", "--local")
}

func TestStackUnstackLocalSaysGitHubKeepsTheStack(t *testing.T) {
	l := unstackLab(t, reply(500, ""))

	got := l.run("unstack", "--local")

	if want := "left stack #20 on GitHub as it is\nforgot the local stack of a, b\n"; got.code != output.OK || got.stdout != want {
		t.Errorf("exit %d %s, stdout %q, want %q", got.code, got.stderr, got.stdout, want)
	}
}

func TestStackUnstackByNumber(t *testing.T) {
	l := unstackLab(t, func(c restCall) (int, string) {
		if c.Path == "/repos/o/r/stacks/7/unstack" {
			return 204, ""
		}
		return 404, `{"message":"Not Found"}`
	})

	if got := l.ok("unstack", "7", "--yes"); got["number"] != 7.0 || fmt.Sprint(got["branches"]) != "[]" || len(l.stacks()) != 1 {
		t.Errorf("got %v, stacks %+v; want #7 unstacked and the local #20 kept", got, l.stacks())
	}
	l.refused(output.NotFound, "not_found", "unstack", "8", "--yes")

	got := l.run("unstack", "20", "--yes")

	if got.code != output.OK || !strings.Contains(got.stderr, "stack #20 is not on GitHub") || got.stdout != "forgot the local stack of a, b\n" || len(l.stacks()) != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q, stacks %+v; want the local stack forgotten", got.code, got.stdout, got.stderr, l.stacks())
	}
}

func TestStackUnstackWhenGitHubRefuses(t *testing.T) {
	l := unstackLab(t, reply(422, `{"message":"every pull request in the stack is locked"}`))

	e := l.refused(output.Unmet, "unstack_refused", "unstack", "--yes")

	if !strings.Contains(fmt.Sprint(e["message"]), "every pull request in the stack is locked") {
		t.Errorf("got %v", e)
	}
}

func TestStackUnstackTriesAgainAfterAConflict(t *testing.T) {
	conflicts := 2
	l := unstackLab(t, func(restCall) (int, string) {
		if conflicts > 0 {
			conflicts--
			return 409, `{"message":"Stack is being modified"}`
		}
		return 204, ""
	})

	l.ok("unstack", "--yes")

	if l.clock.elapsed() != 3*time.Second || len(l.api.Writes()) != 3 {
		t.Errorf("waited %s over %d tries, want 3s over 3", l.clock.elapsed(), len(l.api.Writes()))
	}
	if log := auditLog(t); len(log) != 1 || log[0]["result"].(map[string]any)["status"] != 204.0 {
		t.Errorf("audit log %v, want the status of the try that went through", log)
	}
}

func TestStackUnstackDryRunChangesNothing(t *testing.T) {
	l := unstackLab(t, reply(204, ""))
	before := l.state()

	got := l.run("unstack", "--dry-run")

	if got.code != output.OK || l.state() != before || len(l.api.Calls()) != 0 ||
		!strings.Contains(got.stdout, "POST /repos/o/r/stacks/20/unstack\n") || !strings.Contains(got.stdout, "stacks.json: none left\n") {
		t.Errorf("exit %d %s, changed %v, calls %v, plan:\n%s", got.code, got.stderr, l.state() != before, l.api.Calls(), got.stdout)
	}
}
