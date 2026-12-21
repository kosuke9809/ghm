// Package stack keeps the local stacks of a clone: for each stack its trunk
// and its branches, bottom first. They live in one file in the git common
// directory, so that every worktree of the clone sees the same stacks, and a
// lock keeps two ghm processes from changing them at the same time.
package stack

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Stack is branches built one on top of the other, the bottom one on Trunk.
type Stack struct {
	// Number is the number of the stack on GitHub, or 0 before it is there.
	Number int    `json:"number,omitempty"`
	Trunk  string `json:"trunk"`
	// Branches are bottom first.
	Branches []Branch `json:"branches"`
}

// Branch is one branch of a stack.
type Branch struct {
	Name string `json:"name"`
	// Base is the commit of the branch below, or of the trunk, that the branch
	// was last built on: its own commits are those after Base. A rebase moves
	// those onto the new tip below. It is "" when nothing recorded it.
	Base string `json:"base,omitempty"`
	// PullRequest is the number of the branch's pull request, or 0.
	PullRequest int `json:"pullRequest,omitempty"`
	// Merged is set once the pull request is merged. The branch stays in the
	// stack, and the one above it is built on the branch below it.
	Merged bool `json:"merged,omitempty"`
}

// Names are the names of the branches, bottom first.
func (s *Stack) Names() []string {
	names := make([]string, len(s.Branches))
	for i, b := range s.Branches {
		names[i] = b.Name
	}
	return names
}

// Index is the position of branch in s, 0 at the bottom, or -1 when s does
// not have it. The trunk is not one of the branches.
func (s *Stack) Index(branch string) int {
	return slices.IndexFunc(s.Branches, func(b Branch) bool { return b.Name == branch })
}

// Below is what the branch at i is built on: the nearest unmerged branch below
// it, or the trunk.
func (s *Stack) Below(i int) string {
	for j := i - 1; j >= 0; j-- {
		if !s.Branches[j].Merged {
			return s.Branches[j].Name
		}
	}
	return s.Trunk
}

// Active are the positions of the unmerged branches, bottom first.
func (s *Stack) Active() []int {
	var active []int
	for i, b := range s.Branches {
		if !b.Merged {
			active = append(active, i)
		}
	}
	return active
}

// String is s for a person to read, from the trunk up: "main ← a ← b".
func (s *Stack) String() string {
	return strings.Join(append([]string{s.Trunk}, s.Names()...), " ← ")
}

// File is everything the store holds.
type File struct {
	Version int     `json:"version"`
	Stacks  []Stack `json:"stacks"`
}

// version is the format of the file that this code reads and writes.
const version = 1

var (
	// ErrNoStack means that a branch is in no stack, and is the trunk of none.
	ErrNoStack = errors.New("in no stack")
	// ErrStacked means that a branch is in a stack already. A branch can be in
	// only one, though a trunk can be under several.
	ErrStacked = errors.New("in a stack already")
)

// AmbiguousError means that a branch is the trunk of several stacks and in
// none, so it does not say which stack it means.
type AmbiguousError struct {
	Branch string
	Stacks []Stack
}

func (e *AmbiguousError) Error() string {
	chains := make([]string, len(e.Stacks))
	for i := range e.Stacks {
		chains[i] = e.Stacks[i].String()
	}
	return fmt.Sprintf("%s is the trunk of %d stacks: %s", e.Branch, len(e.Stacks), strings.Join(chains, "; "))
}

// Holding is the stack that has branch as one of its branches, or nil.
func (f *File) Holding(branch string) *Stack {
	for i := range f.Stacks {
		if f.Stacks[i].Index(branch) >= 0 {
			return &f.Stacks[i]
		}
	}
	return nil
}

// Of is the stack that branch is in. For a trunk, which is in no stack, it is
// the stack on top of it, when there is just one. The error is ErrNoStack or
// an *AmbiguousError.
func (f *File) Of(branch string) (*Stack, error) {
	if s := f.Holding(branch); s != nil {
		return s, nil
	}
	var on []int
	for i := range f.Stacks {
		if f.Stacks[i].Trunk == branch {
			on = append(on, i)
		}
	}
	switch len(on) {
	case 0:
		return nil, fmt.Errorf("branch %q is %w", branch, ErrNoStack)
	case 1:
		return &f.Stacks[on[0]], nil
	}
	amb := &AmbiguousError{Branch: branch}
	for _, i := range on {
		amb.Stacks = append(amb.Stacks, f.Stacks[i])
	}
	return nil, amb
}

// Numbered is the stack whose number on GitHub is n, or nil.
func (f *File) Numbered(n int) *Stack {
	i := slices.IndexFunc(f.Stacks, func(s Stack) bool { return n > 0 && s.Number == n })
	if i < 0 {
		return nil
	}
	return &f.Stacks[i]
}

// WithPullRequest is the stack with the branch whose pull request is n, and
// the branch's position in it, or nil.
func (f *File) WithPullRequest(n int) (*Stack, int) {
	for i := range f.Stacks {
		s := &f.Stacks[i]
		if j := slices.IndexFunc(s.Branches, func(b Branch) bool { return n > 0 && b.PullRequest == n }); j >= 0 {
			return s, j
		}
	}
	return nil, -1
}

// Add adds s, unless one of its branches is in a stack already, which is
// ErrStacked.
func (f *File) Add(s Stack) error {
	for _, b := range s.Branches {
		if f.Holding(b.Name) != nil {
			return fmt.Errorf("branch %q is %w", b.Name, ErrStacked)
		}
	}
	f.Stacks = append(f.Stacks, s)
	return nil
}

// Remove removes the stack that s points at, which Of, Holding, Numbered or
// WithPullRequest returned. The pointers they returned before are no good
// afterwards.
func (f *File) Remove(s *Stack) {
	for i := range f.Stacks {
		if &f.Stacks[i] == s {
			f.Stacks = slices.Delete(f.Stacks, i, i+1)
			return
		}
	}
}

// Relation is how the branches of a local stack stand to those of its stack
// on GitHub.
type Relation int

const (
	// Same means that both have the same branches in the same order.
	Same Relation = iota
	// RemoteAhead means that GitHub has every local branch, in order, and more
	// on top of them.
	RemoteAhead
	// LocalAhead means that the local stack has every branch of GitHub's, in
	// order, and more on top that are not submitted yet.
	LocalAhead
	// Diverged means that neither is the other with more on top.
	Diverged
)

func (r Relation) String() string {
	return [...]string{"same", "remote ahead", "local ahead", "diverged"}[r]
}

// Compare tells how the local branches stand to the remote ones, both bottom
// first.
func Compare(local, remote []string) Relation {
	n := min(len(local), len(remote))
	switch {
	case !slices.Equal(local[:n], remote[:n]):
		return Diverged
	case len(local) == len(remote):
		return Same
	case len(local) < len(remote):
		return RemoteAhead
	}
	return LocalAhead
}
