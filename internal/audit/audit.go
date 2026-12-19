// Package audit keeps the audit log (手元ログ): one JSON line for each run
// that changed GitHub, in one file per day, kept for 30 days.
package audit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Entry struct {
	Time    time.Time `json:"time"`
	Repo    string    `json:"repo,omitempty"`
	Command []string  `json:"command"`
	Target  string    `json:"target,omitempty"`
	Result  Result    `json:"result"`
	// Error is the kind of error the run ended with, such as missing_scope.
	Error string `json:"error,omitempty"`
}

type Result struct {
	Status int    `json:"status,omitempty"`
	URL    string `json:"url,omitempty"`
}

const (
	day      = "2006-01-02"
	keepDays = 30
)

// Dir is $XDG_STATE_HOME/ghm, or ~/.local/state/ghm, on every OS.
func Dir() (string, error) {
	if dir := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "ghm"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "ghm"), nil
}

// Append adds e to the file for e.Time's day, YYYY-MM-DD.jsonl, and deletes
// the files of days more than 30 days before it.
func Append(e Entry) error {
	dir, err := Dir()
	if err != nil {
		return err
	}
	os.Chmod(dir, 0o700)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(e); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, e.Time.Format(day)+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line.Bytes()); err != nil {
		f.Close()
		return err
	}
	prune(dir, e.Time)
	return f.Close()
}

func prune(dir string, now time.Time) {
	cutoff := now.AddDate(0, 0, -keepDays).Format(day)
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		date, ok := strings.CutSuffix(f.Name(), ".jsonl")
		if _, err := time.Parse(day, date); ok && err == nil && date < cutoff {
			os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}
