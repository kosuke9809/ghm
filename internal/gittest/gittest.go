// Package gittest keeps tests that run git out of the repository they are run
// from.
package gittest

import (
	"os"
	"strings"
	"testing"
)

// Main is for a package's TestMain. It runs m without the GIT_ variables of
// the caller. git rebase --exec and git hooks set GIT_DIR, which would send
// what a test writes in its temporary repository to the real one.
func Main(m *testing.M) {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			os.Unsetenv(name)
		}
	}
	os.Exit(m.Run())
}
