package ghclient_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/kosuke9809/ghm/internal/ghclient"
)

func TestGraphQLPostsToTheAPIHostAndDecodesData(t *testing.T) {
	var body map[string]any
	api := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		fmt.Fprint(w, `{"data":{"viewer":{"login":"alice"}}}`)
	})
	c := newClient(t, api, api)

	var data struct{ Viewer struct{ Login string } }
	err := ghclient.GraphQL(t.Context(), c, "query($n:Int!){viewer{login}}", map[string]any{"n": 1}, &data)

	if err != nil || data.Viewer.Login != "alice" {
		t.Fatalf("got %+v, %v", data, err)
	}
	req := api.requests()[0]
	if req.Method != http.MethodPost || req.URL.Path != "/graphql" || req.Header.Get("Authorization") != "Bearer "+secret {
		t.Errorf("sent %s %s with Authorization %q", req.Method, req.URL.Path, req.Header.Get("Authorization"))
	}
	want := map[string]any{"query": "query($n:Int!){viewer{login}}", "variables": map[string]any{"n": 1.0}}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body = %v, want %v", body, want)
	}
}

func TestGraphQLReturnsErrorsAsGraphQLError(t *testing.T) {
	api := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a Repository"}]}`)
	})
	c := newClient(t, api, api)

	err := ghclient.GraphQL(t.Context(), c, "{}", nil, &struct{}{})

	gqlErr, ok := errors.AsType[*ghclient.GraphQLError](err)
	if !ok || gqlErr.Type() != "NOT_FOUND" || err.Error() != "Could not resolve to a Repository" {
		t.Fatalf("err = %#v", err)
	}
}
