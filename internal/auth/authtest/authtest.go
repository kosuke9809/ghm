// Package authtest runs auth.Fill against real git with a fake credential
// helper, isolated from the user's git configuration.
package authtest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth"
)

// Git points git at an empty global config and an empty working directory for
// the rest of the test. A non-empty helper script becomes git's only
// credential helper.
func Git(t *testing.T, helper string) {
	t.Helper()
	dir := t.TempDir()
	config := ""
	if helper != "" {
		path := filepath.Join(dir, "helper.sh")
		if err := os.WriteFile(path, []byte(helper), 0o755); err != nil {
			t.Fatal(err)
		}
		config = "[credential]\n\thelper = " + path + "\n"
	}
	configPath := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(configPath, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", configPath)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Chdir(dir)
}

// Helper is a credential helper script that answers get with secret.
func Helper(secret string) string {
	return "#!/bin/sh\ncat >/dev/null\n[ \"$1\" = get ] && printf 'username=ghm-test\\npassword=%s\\n' '" + secret + "'\n"
}

// Token returns a token holding secret, read through auth.Fill.
func Token(t *testing.T, secret string) auth.Token {
	t.Helper()
	Git(t, Helper(secret))
	tok, err := auth.Fill(t.Context(), auth.Request{Host: "github.com"})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}
