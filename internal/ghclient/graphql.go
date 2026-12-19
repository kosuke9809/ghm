package ghclient

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/go-github/v93/github"
)

// GraphQLError is the errors array of a GraphQL response, which GitHub sends
// with status 200.
type GraphQLError struct {
	Errors []GraphQLErrorItem
}

type GraphQLErrorItem struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func (e *GraphQLError) Error() string {
	messages := make([]string, len(e.Errors))
	for i, item := range e.Errors {
		messages[i] = item.Message
	}
	return strings.Join(messages, "; ")
}

// Type is the type of the first error, such as NOT_FOUND or FORBIDDEN.
func (e *GraphQLError) Type() string { return e.Errors[0].Type }

// GraphQL posts query with vars to the graphql endpoint next to the client's
// REST API, through the same transport, and decodes the response's data into
// data.
func GraphQL(ctx context.Context, c *github.Client, query string, vars map[string]any, data any) error {
	req, err := c.NewRequest(ctx, http.MethodPost, "graphql", map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	var resp struct {
		Data   json.RawMessage
		Errors []GraphQLErrorItem
	}
	if _, err := c.Do(req, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		return &GraphQLError{Errors: resp.Errors}
	}
	return json.Unmarshal(resp.Data, data)
}
