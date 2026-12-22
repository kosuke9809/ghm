package stack_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/stack"
)

func noSleep(context.Context, time.Duration) error { return nil }

func add(s stack.Stack) func(*stack.File) error {
	return func(f *stack.File) error { return f.Add(s) }
}

func TestStoreKeepsWhatUpdateLeaves(t *testing.T) {
	store := stack.Open(t.TempDir())
	want := stack.Stack{Number: 7, Trunk: "main", Branches: []stack.Branch{{Name: "a", Base: "abc", PullRequest: 3, Merged: true}, {Name: "b"}}}

	if err := store.Update(t.Context(), noSleep, add(want)); err != nil {
		t.Fatal(err)
	}

	f, err := store.Read()
	if err != nil || len(f.Stacks) != 1 || !reflect.DeepEqual(f.Stacks[0], want) {
		t.Fatalf("read %+v, %v; want %+v", f, err, want)
	}
	if entries, _ := os.ReadDir(filepath.Dir(store.Path())); len(entries) != 2 {
		t.Errorf("the store holds %v, want only the stacks and the lock", entries)
	}
}

func TestStoreWithoutStacksIsEmpty(t *testing.T) {
	f, err := stack.Open(t.TempDir()).Read()

	if err != nil || len(f.Stacks) != 0 {
		t.Errorf("got %+v, %v; want no stacks", f, err)
	}
}

func TestUpdateWritesNothingWhenChangeFails(t *testing.T) {
	store := stack.Open(t.TempDir())
	if err := store.Update(t.Context(), noSleep, add(stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "a"}}})); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("git failed")

	err := store.Update(t.Context(), noSleep, func(f *stack.File) error {
		f.Stacks = nil
		return failed
	})

	if f, _ := store.Read(); !errors.Is(err, failed) || len(f.Stacks) != 1 {
		t.Errorf("got %v and %d stacks, want the change's error and the stack kept", err, len(f.Stacks))
	}
}

func TestUpdateWaitsForTheLockThenGivesUp(t *testing.T) {
	store := stack.Open(t.TempDir())
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		done <- store.Update(context.Background(), noSleep, func(*stack.File) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var waited time.Duration
	sleep := func(_ context.Context, d time.Duration) error {
		waited += d
		return nil
	}

	err := store.Update(t.Context(), sleep, add(stack.Stack{Trunk: "main"}))

	if !errors.Is(err, stack.ErrLocked) || waited != stack.LockWait {
		t.Errorf("got %v after waiting %s, want ErrLocked after %s", err, waited, stack.LockWait)
	}
}

func TestUpdatesOneAfterTheOtherLoseNothing(t *testing.T) {
	store := stack.Open(t.TempDir())
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		wg.Go(func() {
			// Update sleeps at most 50 times, and a busy machine needs more than 50ms for the others.
			sleep := func(context.Context, time.Duration) error { time.Sleep(20 * time.Millisecond); return nil }
			if err := store.Update(t.Context(), sleep, add(stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: name}}})); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	if f, _ := store.Read(); len(f.Stacks) != 8 {
		t.Errorf("got %d stacks, want 8", len(f.Stacks))
	}
}

func TestReadRefusesAFormatItDoesNotKnow(t *testing.T) {
	store := stack.Open(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(store.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Path(), []byte(`{"version":2,"stacks":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Read(); err == nil {
		t.Error("read a format from a newer ghm")
	}
	if err := store.Update(t.Context(), noSleep, func(*stack.File) error { return nil }); err == nil {
		t.Error("overwrote a format from a newer ghm")
	}
}

func TestAddRefusesABranchThatIsStackedAlready(t *testing.T) {
	f := &stack.File{}
	if err := f.Add(stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "a"}}}); err != nil {
		t.Fatal(err)
	}

	err := f.Add(stack.Stack{Trunk: "a", Branches: []stack.Branch{{Name: "b"}, {Name: "a"}}})

	if !errors.Is(err, stack.ErrStacked) || len(f.Stacks) != 1 {
		t.Errorf("got %v with %d stacks, want ErrStacked and one stack", err, len(f.Stacks))
	}
}

func TestOfFindsTheStackOfABranchOrOfItsOnlyTrunk(t *testing.T) {
	f := &stack.File{Stacks: []stack.Stack{
		{Trunk: "main", Branches: []stack.Branch{{Name: "a"}, {Name: "b"}}},
		{Trunk: "a", Branches: []stack.Branch{{Name: "c"}}},
		{Trunk: "dev", Branches: []stack.Branch{{Name: "d"}}},
		{Trunk: "dev", Branches: []stack.Branch{{Name: "e"}}},
	}}

	for branch, want := range map[string]string{"b": "main ← a ← b", "a": "main ← a ← b", "c": "a ← c", "main": "main ← a ← b"} {
		if s, err := f.Of(branch); err != nil || s.String() != want {
			t.Errorf("Of(%q) = %v, %v; want %s", branch, s, err, want)
		}
	}
	if _, err := f.Of("x"); !errors.Is(err, stack.ErrNoStack) {
		t.Errorf("Of(x) = %v, want ErrNoStack", err)
	}
	if _, err := f.Of("dev"); !errors.As(err, new(*stack.AmbiguousError)) {
		t.Errorf("Of(dev) = %v, want an AmbiguousError", err)
	}
}

func TestFindByNumbers(t *testing.T) {
	f := &stack.File{Stacks: []stack.Stack{
		{Trunk: "main", Branches: []stack.Branch{{Name: "a"}}},
		{Number: 9, Trunk: "main", Branches: []stack.Branch{{Name: "b", PullRequest: 4}, {Name: "c", PullRequest: 5}}},
	}}

	if s := f.Numbered(9); s == nil || s.Trunk != "main" || s.Branches[0].Name != "b" {
		t.Errorf("Numbered(9) = %v", s)
	}
	if s, i := f.WithPullRequest(5); s == nil || s.Branches[i].Name != "c" {
		t.Errorf("WithPullRequest(5) = %v, %d", s, i)
	}
	if f.Numbered(0) != nil || f.Numbered(4) != nil {
		t.Error("found a stack by a number it does not have")
	}
	if s, _ := f.WithPullRequest(0); s != nil {
		t.Error("found a branch without a pull request by 0")
	}
}

func TestRemoveRemovesThatStack(t *testing.T) {
	f := &stack.File{Stacks: []stack.Stack{
		{Trunk: "main", Branches: []stack.Branch{{Name: "a"}}},
		{Trunk: "main", Branches: []stack.Branch{{Name: "b"}}},
	}}

	f.Remove(f.Holding("a"))

	if len(f.Stacks) != 1 || f.Holding("b") == nil {
		t.Errorf("left %+v, want only the stack of b", f.Stacks)
	}
}

func TestBelowSkipsMergedBranches(t *testing.T) {
	s := stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "a", Merged: true}, {Name: "b"}, {Name: "c", Merged: true}, {Name: "d"}}}

	for i, want := range []string{"main", "main", "b", "b"} {
		if got := s.Below(i); got != want {
			t.Errorf("Below(%d) = %s, want %s", i, got, want)
		}
	}
	if got := s.Active(); !reflect.DeepEqual(got, []int{1, 3}) {
		t.Errorf("Active() = %v, want [1 3]", got)
	}
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		local, remote []string
		want          stack.Relation
	}{
		{[]string{"a", "b"}, []string{"a", "b"}, stack.Same},
		{[]string{"a"}, []string{"a", "b"}, stack.RemoteAhead},
		{nil, []string{"a"}, stack.RemoteAhead},
		{[]string{"a", "b", "c"}, []string{"a", "b"}, stack.LocalAhead},
		{[]string{"a", "c"}, []string{"a", "b"}, stack.Diverged},
		{[]string{"b", "a"}, []string{"a", "b"}, stack.Diverged},
		{[]string{"a", "c", "d"}, []string{"a", "b"}, stack.Diverged},
	} {
		if got := stack.Compare(c.local, c.remote); got != c.want {
			t.Errorf("Compare(%v, %v) = %s, want %s", c.local, c.remote, got, c.want)
		}
	}
}
