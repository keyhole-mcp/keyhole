// Package control is the daemon control API: HTTP/JSON over a Unix socket
// that only accepts connections from the daemon's own user.
package control

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/approval"
	"github.com/keyhole-mcp/keyhole/internal/backend"
	"github.com/keyhole-mcp/keyhole/internal/events"
	"github.com/keyhole-mcp/keyhole/internal/spec"
)

// Server statuses in an ApplyResponse.
const (
	StatusReady  = "ready"
	StatusDenied = "denied"
	StatusError  = "error"
)

// ApplyRequest creates or updates the profile of ProjectDir.
type ApplyRequest struct {
	ProjectDir string    `json:"projectDir"`
	Spec       spec.File `json:"spec"`
}

// ServerStatus is the outcome of an apply for one server. Headers carry only
// the endpoint bearer token, never a backend secret.
type ServerStatus struct {
	Status  string            `json:"status"`
	Error   string            `json:"error,omitempty"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

// ApplyResponse lists every server of the applied profile. Harnesses
// holds, by harness, the names the client emitted into its file last time.
type ApplyResponse struct {
	Profile   string                  `json:"profile"`
	Servers   map[string]ServerStatus `json:"servers"`
	Harnesses map[string][]string     `json:"harnesses"`
}

// ProfileStatus describes a stored profile without its token.
type ProfileStatus struct {
	ID         string              `json:"id"`
	ProjectDir string              `json:"projectDir"`
	Servers    []string            `json:"servers"`
	Harnesses  map[string][]string `json:"harnesses"` // managed names by harness
	LastUsed   time.Time           `json:"lastUsed"`
	Updated    time.Time           `json:"updated"`
}

// StatusResponse is the daemon state.
type StatusResponse struct {
	Profiles  []ProfileStatus         `json:"profiles"`
	Backends  []backend.Stat          `json:"backends"`
	Providers []string                `json:"providers"`
	Pending   []approval.PendingEntry `json:"pending"`
	// Events are the unacknowledged security events, oldest first, and
	// EventsDropped the number dropped from the full list since the last
	// acknowledgement.
	Events        []events.Event `json:"events"`
	EventsDropped int            `json:"eventsDropped"`
}

// AckRequest acknowledges the security events with ID <= UpTo.
type AckRequest struct {
	UpTo uint64 `json:"upTo"`
}

// ApprovalsResponse lists remembered approvals and requests waiting for a
// CLI decision.
type ApprovalsResponse struct {
	Approved []approval.Entry        `json:"approved"`
	Pending  []approval.PendingEntry `json:"pending"`
}

// PruneResponse lists the removed profile ids.
type PruneResponse struct {
	Removed []string `json:"removed"`
}

// Service is what the control server exposes; the daemon implements it.
// Errors of type *Error choose the HTTP status; any other error is a 500.
type Service interface {
	Apply(ctx context.Context, id string, req ApplyRequest) (ApplyResponse, error)
	Remove(id string) error
	List() []ProfileStatus
	Status() StatusResponse
	FlushSecrets()
	Approvals() ApprovalsResponse
	Revoke(profile, server string) error
	Approve(id string) error
	Deny(id string) error
	SetHarnesses(id string, managed map[string][]string) error
	Prune() ([]string, error)
	AckEvents(upTo uint64)
}

// Error is an API error with its HTTP status. The client returns it for
// every non-2xx response.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

// Errorf builds an *Error.
func Errorf(code int, format string, a ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// ErrDaemonDown means the control socket is missing or refuses connections.
var ErrDaemonDown = errors.New("keyhole daemon is not running")

type daemonDownError struct{ path string }

func (e daemonDownError) Error() string {
	return "keyhole daemon is not running (socket " + e.path + "). Start it with: keyhole service install  (or: systemctl --user start keyhole / launchctl kickstart gui/$UID/io.github.keyhole-mcp.keyhole)"
}

func (daemonDownError) Is(target error) bool { return target == ErrDaemonDown }
