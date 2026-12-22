// Package gittest keeps tests that run git out of the repository they are run
// from.
package gittest

import (
	"os"
	"strings"
	"testing"
)

// Main is a package's TestMain with Setup.
func Main(m *testing.M) {
	Setup()
	os.Exit(m.Run())
}

// Setup is for a TestMain before it runs the tests. It drops the GIT_ variables of
// the caller. git rebase --exec and git hooks set GIT_DIR, which would send
// what a test writes in its temporary repository to the real one. It also keeps
// git from starting maintenance in the background, which would change a
// repository while a test looks at it.
func Setup() {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			os.Unsetenv(name)
		}
	}
	for name, value := range map[string]string{
		"GIT_CONFIG_COUNT": "2",
		"GIT_CONFIG_KEY_0": "maintenance.auto", "GIT_CONFIG_VALUE_0": "false",
		"GIT_CONFIG_KEY_1": "gc.auto", "GIT_CONFIG_VALUE_1": "0",
	} {
		os.Setenv(name, value)
	}
}
