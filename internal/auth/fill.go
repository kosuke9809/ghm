// Package auth reads the user's credential from git's credential helpers.
// It only ever runs `git credential fill`, never approve or reject, so the
// stored credential is never changed.
package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Request names the credential to look up. Username is the user@ part of the
// remote URL, if any. Git adds credential.<url>.username from its own config.
type Request struct {
	Host     string
	Username string
}

// ErrNoCredential means git returned no usable credential.
var ErrNoCredential = errors.New("no credential from git")

// Fill asks git for the credential without ever prompting. Git's output is
// never included in the returned error, because it can contain the secret.
func Fill(ctx context.Context, req Request) (Token, error) {
	if strings.ContainsAny(req.Host+req.Username, "\n\x00") {
		return Token{}, errors.New("auth: credential request contains a newline or NUL")
	}
	input := "protocol=https\nhost=" + req.Host + "\n"
	if req.Username != "" {
		input += "username=" + req.Username + "\n"
	}

	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", "credential", "fill")
	cmd.Stdin = strings.NewReader(input + "\n")
	cmd.Stdout = &out
	cmd.Env = append(os.Environ(), "GCM_INTERACTIVE=never", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=")
	if cmd.Run() == nil {
		for line := range strings.Lines(out.String()) {
			if pw, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "password="); ok && pw != "" {
				return Token{secret: &pw}, nil
			}
		}
	}
	return Token{}, fmt.Errorf("%w for %s: run `git fetch` once to log in", ErrNoCredential, req.Host)
}
