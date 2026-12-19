package auth

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
)

const redacted = "[REDACTED]"

// Token is a credential read from git. It never prints, marshals, or logs its
// secret. SetAuthHeader is the only way the secret leaves this package.
type Token struct {
	secret *string
}

func (Token) String() string { return redacted }

func (Token) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

func (Token) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

func (Token) LogValue() slog.Value { return slog.StringValue(redacted) }

// SetAuthHeader sets the Authorization header of r to the token.
func (t Token) SetAuthHeader(r *http.Request) {
	r.Header.Set("Authorization", "Bearer "+*t.secret)
}
