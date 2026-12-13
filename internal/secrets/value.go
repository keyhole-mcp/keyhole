// Package secrets resolves secret references through pluggable providers and
// keeps plaintext out of logs and serialized output.
package secrets

import (
	"fmt"
	"log/slog"
)

const redacted = "[REDACTED]"

// Value holds a secret. Every formatting path prints [REDACTED]; Reveal is the
// only plaintext accessor. The plaintext sits behind a pointer so that
// reflection-based printing of unexported fields shows an address, never the
// plaintext.
type Value struct{ p *string }

// NewValue wraps a plaintext secret.
func NewValue(s string) Value { return Value{p: &s} }

// Reveal returns the plaintext.
func (v Value) Reveal() string {
	if v.p == nil {
		return ""
	}
	return *v.p
}

// String returns the redaction marker.
func (Value) String() string { return redacted }

// GoString returns the redaction marker (%#v).
func (Value) GoString() string { return redacted }

// Format redacts under every fmt verb (%v %s %x %q %d ...).
func (Value) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// LogValue redacts the value in slog output.
func (Value) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON redacts the value in JSON output.
func (Value) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText redacts the value in text encodings.
func (Value) MarshalText() ([]byte, error) { return []byte(redacted), nil }
