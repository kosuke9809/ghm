package commands_test

import (
	"strings"
	"testing"
)

func TestStackViewShowsAQueuedPullRequest(t *testing.T) {
	queued := strings.Replace(stackPRNode(11, "a", "OPEN"), `"isInMergeQueue":false`, `"isInMergeQueue":true`, 1)
	l := newStackLab(t, map[string]route{"POST /graphql": stackGraphQL(map[string][]string{"a": {queued}}, nil)})
	l.ok("init", "a")

	got := l.run("view", "--short")

	if want := "» a ◎ #11 (current)\n└ main\n"; got.stdout != want {
		t.Errorf("stdout %q, want %q", got.stdout, want)
	}
}
