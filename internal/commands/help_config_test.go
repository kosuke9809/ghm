package commands

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/config"
)

func TestHelpConfigShowsEveryKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	none, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	stdout, _ := runGHM(t, "help", "config")
	var example []string
	for line := range strings.SplitSeq(stdout, "\n") {
		if yaml, ok := strings.CutPrefix(line, "  "); ok {
			example = append(example, yaml)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "ghm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ghm", "config.yml"), []byte(strings.Join(example, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := config.Load("")
	if err != nil {
		t.Fatalf("the example of help config does not load: %v", err)
	}
	var unset func(path string, got, none reflect.Value)
	unset = func(path string, got, none reflect.Value) {
		if got.Kind() == reflect.Struct {
			for i := range got.NumField() {
				unset(path+"."+got.Type().Field(i).Name, got.Field(i), none.Field(i))
			}
		} else if reflect.DeepEqual(got.Interface(), none.Interface()) {
			t.Errorf("the example of help config does not set %s", path)
		}
	}
	unset("Config", reflect.ValueOf(got), reflect.ValueOf(none))
}
