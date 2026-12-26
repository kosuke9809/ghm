package issues

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Drafts are the comments being written, by issue. Each is also a file in Dir,
// so that a closed terminal does not take what was typed with it.
type Drafts struct {
	Dir  string
	text map[int]string
}

// OpenDrafts reads the drafts of earlier runs.
func OpenDrafts(dir string) Drafts {
	d := Drafts{dir, map[int]string{}}
	files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	for _, f := range files {
		n, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".md"))
		if b, readErr := os.ReadFile(f); err == nil && readErr == nil {
			d.text[n] = string(b)
		}
	}
	return d
}

func (d Drafts) path(number int) string { return filepath.Join(d.Dir, strconv.Itoa(number)+".md") }

func (d Drafts) Get(number int) string { return d.text[number] }

// Set keeps text, or forgets the draft when text is blank. The file is replaced
// at once, so that a crash leaves the old text or the new one.
func (d Drafts) Set(number int, text string) error {
	if strings.TrimSpace(text) == "" {
		delete(d.text, number)
		if err := os.Remove(d.path(number)); !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	d.text[number] = text
	if err := os.MkdirAll(d.Dir, 0o700); err != nil {
		return err
	}
	next := d.path(number) + ".new"
	if err := os.WriteFile(next, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Rename(next, d.path(number))
}
