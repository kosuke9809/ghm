package auth_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth"
	"github.com/kosuke9809/ghm/internal/auth/authtest"
)

type holder struct {
	Exported   auth.Token
	unexported auth.Token
}

func TestTokenNeverRevealsSecret(t *testing.T) {
	tok := authtest.Token(t, secret)
	req := httptest.NewRequest("GET", "https://api.github.com/", nil)
	tok.SetAuthHeader(req)
	if !strings.Contains(req.Header.Get("Authorization"), secret) {
		t.Fatal("token does not hold the secret, so this test would prove nothing")
	}

	h := holder{Exported: tok, unexported: tok}
	var outputs []string
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%p"} {
		outputs = append(outputs,
			fmt.Sprintf(verb, tok),
			fmt.Sprintf(verb, &tok),
			fmt.Sprintf(verb, h),
			fmt.Sprintf(verb, &h),
			fmt.Sprintf(verb, []auth.Token{tok}),
		)
	}
	outputs = append(outputs, tok.String(), fmt.Sprint(tok), fmt.Sprintln(h))

	for _, v := range []any{tok, &tok, h, map[string]auth.Token{"t": tok}} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, string(b))
	}

	var logs bytes.Buffer
	for _, logger := range []*slog.Logger{
		slog.New(slog.NewTextHandler(&logs, nil)),
		slog.New(slog.NewJSONHandler(&logs, nil)),
	} {
		logger.Info("token", "tok", tok, "ptr", &tok, "holder", h)
		logger.Info("token", slog.Any("tok", tok), slog.Group("g", "tok", tok))
	}
	outputs = append(outputs, logs.String())

	for _, out := range outputs {
		if strings.Contains(out, secret) {
			t.Errorf("secret leaked: %s", out)
		}
	}
	for _, want := range []string{
		"tok=[REDACTED]",
		`"tok":"[REDACTED]"`,
		`"holder":{"Exported":"[REDACTED]"}`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs lack %s:\n%s", want, logs.String())
		}
	}
	if got := fmt.Sprintf("%#v", tok); got != "[REDACTED]" {
		t.Errorf("%%#v = %q, want [REDACTED]", got)
	}
	if b, _ := json.Marshal(tok); string(b) != `"[REDACTED]"` {
		t.Errorf("json = %s, want \"[REDACTED]\"", b)
	}
}
