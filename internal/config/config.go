// Package config reads ghm's settings: the user's config.yml, then the
// repository's .ghm.yml, which overrides it key by key.
package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v4"
)

type Config struct {
	PR PR
	// ReviewBots maps an alias, such as copilot, to the logins it stands for.
	ReviewBots map[string][]string
}

type PR struct {
	Template  string
	Reviewers []string
	Labels    []string
	// Sync is how pr sync takes in the base: "merge" or "rebase".
	Sync string
}

// ErrInvalid means a config file is not YAML of the shape ghm reads.
var ErrInvalid = errors.New("invalid config")

// file is one config file. A nil pointer is a key the file does not set.
type file struct {
	PR *struct {
		Template  *string   `yaml:"template"`
		Reviewers *[]string `yaml:"reviewers"`
		Labels    *[]string `yaml:"labels"`
		Sync      *string   `yaml:"sync"`
	} `yaml:"pr"`
	ReviewBots map[string][]string `yaml:"review_bots"`
}

// UserPath is $XDG_CONFIG_HOME/ghm/config.yml, or ~/.config/ghm/config.yml,
// on every OS.
func UserPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "ghm", "config.yml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ghm", "config.yml"), nil
}

// Load reads the user's config file, then .ghm.yml in repoRoot unless
// repoRoot is "". A missing file sets nothing.
func Load(repoRoot string) (Config, error) {
	cfg := Config{PR: PR{Sync: "merge"}}
	user, err := UserPath()
	if err != nil {
		return Config{}, err
	}
	paths := []string{user}
	if repoRoot != "" {
		paths = append(paths, filepath.Join(repoRoot, ".ghm.yml"))
	}
	for _, path := range paths {
		if err := cfg.apply(path); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func (c *Config) apply(path string) error {
	r, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer r.Close()
	loader, err := yaml.NewLoader(r, yaml.WithKnownFields())
	if err != nil {
		return err
	}
	var f file
	if err := loader.Load(&f); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	if pr := f.PR; pr != nil {
		if pr.Sync != nil && *pr.Sync != "merge" && *pr.Sync != "rebase" {
			return fmt.Errorf("%w: %s: pr.sync must be merge or rebase, not %q", ErrInvalid, path, *pr.Sync)
		}
		set(&c.PR.Template, pr.Template)
		set(&c.PR.Reviewers, pr.Reviewers)
		set(&c.PR.Labels, pr.Labels)
		set(&c.PR.Sync, pr.Sync)
	}
	for alias, logins := range f.ReviewBots {
		if c.ReviewBots == nil {
			c.ReviewBots = map[string][]string{}
		}
		c.ReviewBots[alias] = logins
	}
	return nil
}

func set[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}
