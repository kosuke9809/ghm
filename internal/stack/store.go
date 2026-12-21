package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Store is where a clone keeps its stacks: a ghm directory in its git common
// directory, which all its worktrees share.
type Store struct{ dir string }

// Open is the store of the clone whose git common directory is commonDir, as
// git rev-parse --git-common-dir prints it.
func Open(commonDir string) Store {
	return Store{dir: filepath.Join(commonDir, "ghm")}
}

// Path is the file that holds the stacks.
func (s Store) Path() string { return filepath.Join(s.dir, "stacks.json") }

func (s Store) lockPath() string { return filepath.Join(s.dir, "stacks.lock") }

// Read reads the stacks. It needs no lock, since a write puts a whole new file
// in place of the old one.
func (s Store) Read() (*File, error) {
	data, err := os.ReadFile(s.Path())
	if errors.Is(err, os.ErrNotExist) {
		return &File{Version: version}, nil
	}
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s is not a stack file: %w", s.Path(), err)
	}
	if f.Version != version {
		return nil, fmt.Errorf("%s has stacks in format %d, and this ghm knows only format %d; use a newer ghm", s.Path(), f.Version, version)
	}
	return &f, nil
}

// ErrLocked means that another process held the store's lock for all of
// LockWait.
var ErrLocked = errors.New("another ghm command is changing the stacks")

const (
	// LockWait is how long Update waits for another process to release the
	// lock.
	LockWait = 5 * time.Second
	// lockRetry is how often Update tries to take the lock meanwhile.
	lockRetry = 100 * time.Millisecond
)

// Update takes the store's lock, reads the stacks, lets change change them,
// and writes them back unless change fails. While another process holds the
// lock, it tries again after each sleep of lockRetry, and after LockWait gives
// up with ErrLocked. The lock goes when the process ends, however it ends.
func (s Store) Update(ctx context.Context, sleep func(context.Context, time.Duration) error, change func(*File) error) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	for waited := time.Duration(0); ; waited += lockRetry {
		held, err := tryLock(lock)
		if err != nil {
			return fmt.Errorf("locking %s: %w", s.lockPath(), err)
		}
		if held {
			break
		}
		if waited >= LockWait {
			return fmt.Errorf("%w: %s stayed locked for %s", ErrLocked, s.lockPath(), LockWait)
		}
		if err := sleep(ctx, lockRetry); err != nil {
			return err
		}
	}
	defer unlock(lock)

	f, err := s.Read()
	if err != nil {
		return err
	}
	if err := change(f); err != nil {
		return err
	}
	return s.write(f)
}

// write replaces the file with f in one rename, so that a reader sees either
// the old stacks or the new ones. A file left by a write that died before the
// rename has a name that no one reads.
func (s Store) write(f *File) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".stacks-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.Path())
}
