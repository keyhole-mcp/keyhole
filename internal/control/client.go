package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/profile"
)

// callTimeout bounds every call except Apply, which waits on approval
// dialogs and is bounded by its context only.
const callTimeout = 30 * time.Second

// Client talks to the daemon over the control socket.
type Client struct {
	path string
	hc   *http.Client
}

// NewClient returns a client for the socket at sockPath.
func NewClient(sockPath string) *Client {
	return &Client{path: sockPath, hc: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		},
	}}}
}

// Apply creates or updates the profile of req.ProjectDir (an absolute path).
// It waits for approval dialogs; cancel ctx to give up.
func (c *Client) Apply(ctx context.Context, req ApplyRequest) (ApplyResponse, error) {
	var resp ApplyResponse
	id, err := profile.ID(req.ProjectDir)
	if err != nil {
		return resp, err
	}
	err = c.do(ctx, http.MethodPut, "/v1/profiles/"+url.PathEscape(id), req, &resp)
	return resp, err
}

// SetHarnesses records the project's harnesses, each with the server names
// emitted into its file. It replaces what was recorded before.
func (c *Client) SetHarnesses(id string, managed map[string][]string) error {
	if managed == nil {
		managed = map[string][]string{}
	}
	return c.call(http.MethodPut, "/v1/profiles/"+url.PathEscape(id)+"/harnesses", managed, nil)
}

// Remove deletes a profile and stops its backends.
func (c *Client) Remove(id string) error {
	return c.call(http.MethodDelete, "/v1/profiles/"+url.PathEscape(id), nil, nil)
}

// List returns the stored profiles.
func (c *Client) List() ([]ProfileStatus, error) {
	var out []ProfileStatus
	err := c.call(http.MethodGet, "/v1/profiles", nil, &out)
	return out, err
}

// Status returns the daemon state.
func (c *Client) Status() (StatusResponse, error) {
	var out StatusResponse
	err := c.call(http.MethodGet, "/v1/status", nil, &out)
	return out, err
}

// FlushSecrets drops the daemon's secret cache.
func (c *Client) FlushSecrets() error {
	return c.call(http.MethodPost, "/v1/secrets/flush", nil, nil)
}

// AckEvents acknowledges the security events with ID <= upTo.
func (c *Client) AckEvents(upTo uint64) error {
	return c.call(http.MethodPost, "/v1/events/ack", AckRequest{UpTo: upTo}, nil)
}

// Prune removes stale profiles and returns their ids.
func (c *Client) Prune() ([]string, error) {
	var out PruneResponse
	err := c.call(http.MethodPost, "/v1/prune", nil, &out)
	return out.Removed, err
}

// Approvals lists remembered and pending approvals.
func (c *Client) Approvals() (ApprovalsResponse, error) {
	var out ApprovalsResponse
	err := c.call(http.MethodGet, "/v1/approvals", nil, &out)
	return out, err
}

// Revoke forgets the approvals of one server of a profile.
func (c *Client) Revoke(profile, server string) error {
	return c.call(http.MethodDelete, "/v1/approvals/"+url.PathEscape(profile)+"/"+url.PathEscape(server), nil, nil)
}

// Approve answers a pending CLI approval with yes.
func (c *Client) Approve(id string) error {
	return c.call(http.MethodPost, "/v1/approvals/pending/"+url.PathEscape(id)+"/approve", nil, nil)
}

// Deny answers a pending CLI approval with no.
func (c *Client) Deny(id string) error {
	return c.call(http.MethodPost, "/v1/approvals/pending/"+url.PathEscape(id)+"/deny", nil, nil)
}

func (c *Client) call(method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return c.do(ctx, method, path, in, out)
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://keyhole"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return daemonDownError{c.path}
		}
		return fmt.Errorf("control request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(b, &e) != nil || e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		return &Error{Code: resp.StatusCode, Msg: e.Error}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("control response: %w", err)
	}
	return nil
}
