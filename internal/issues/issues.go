// Package issues lets a person go through issues on one screen: pick one, read
// it, comment on it, close it.
package issues

import (
	"context"
	"time"
)

type Issue struct {
	Number int
	Title  string
	// State is OPEN or CLOSED, and StateReason why, in the words of GraphQL.
	State, StateReason   string
	URL                  string
	Author               string
	Labels, Assignees    []string
	CreatedAt, UpdatedAt time.Time

	// Body, Comments and Viewer are empty in a list.
	Body string
	// Comments are the last ones, oldest first. CommentCount counts all.
	Comments     []Comment
	CommentCount int
	// Viewer is the login that comments are posted as.
	Viewer string
}

type Comment struct {
	Author string
	// Mine is set when Viewer wrote it.
	Mine      bool
	CreatedAt time.Time
	Body      string
}

// GitHub is what the screen asks of GitHub. An error from a write does not mean
// that nothing was written.
type GitHub interface {
	List(ctx context.Context) ([]Issue, error)
	Read(ctx context.Context, number int) (Issue, error)
	Comment(ctx context.Context, number int, body string) error
	// Close takes COMPLETED, NOT_PLANNED or DUPLICATE.
	Close(ctx context.Context, number int, reason string) error
	Reopen(ctx context.Context, number int) error
}
