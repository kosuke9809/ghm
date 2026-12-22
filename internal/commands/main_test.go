package commands_test

import (
	"flag"
	"fmt"
	"os"
	"testing"

	"github.com/kosuke9809/ghm/internal/gittest"
)

func TestMain(m *testing.M) {
	gittest.Setup()
	// The same commit has the same name in every run, which the golden files hold.
	for _, name := range []string{"GIT_AUTHOR_DATE", "GIT_COMMITTER_DATE"} {
		os.Setenv(name, "2026-12-20T00:00:00Z")
	}
	flag.Parse()
	code := m.Run()
	whole := flag.Lookup("test.run").Value.String() == "" && flag.Lookup("test.skip").Value.String() == "" && code == 0
	if err := checkGolden(whole); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}
