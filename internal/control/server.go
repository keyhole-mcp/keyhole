package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/events"
)

// maxBody bounds request bodies.
const maxBody = 1 << 20

// NewHandler routes the control API to svc. Every error answers
// {"error": "..."}; unknown routes answer 404.
func NewHandler(svc Service) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/profiles/{id}", func(w http.ResponseWriter, r *http.Request) {
		var req ApplyRequest
		if !decode(w, r, &req) {
			return
		}
		resp, err := svc.Apply(r.Context(), r.PathValue("id"), req)
		reply(w, resp, err)
	})
	mux.HandleFunc("PUT /v1/profiles/{id}/harnesses", func(w http.ResponseWriter, r *http.Request) {
		var managed map[string][]string
		if !decode(w, r, &managed) {
			return
		}
		reply(w, nil, svc.SetHarnesses(r.PathValue("id"), managed))
	})
	mux.HandleFunc("DELETE /v1/profiles/{id}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, nil, svc.Remove(r.PathValue("id")))
	})
	mux.HandleFunc("GET /v1/profiles", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, svc.List(), nil)
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, svc.Status(), nil)
	})
	mux.HandleFunc("POST /v1/secrets/flush", func(w http.ResponseWriter, _ *http.Request) {
		svc.FlushSecrets()
		reply(w, nil, nil)
	})
	mux.HandleFunc("POST /v1/prune", func(w http.ResponseWriter, _ *http.Request) {
		ids, err := svc.Prune()
		reply(w, PruneResponse{Removed: ids}, err)
	})
	mux.HandleFunc("POST /v1/events/ack", func(w http.ResponseWriter, r *http.Request) {
		var req AckRequest
		if !decode(w, r, &req) {
			return
		}
		svc.AckEvents(req.UpTo)
		reply(w, nil, nil)
	})
	mux.HandleFunc("GET /v1/approvals", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, svc.Approvals(), nil)
	})
	mux.HandleFunc("DELETE /v1/approvals/{profile}/{server}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, nil, svc.Revoke(r.PathValue("profile"), r.PathValue("server")))
	})
	mux.HandleFunc("POST /v1/approvals/pending/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		reply(w, nil, svc.Approve(r.PathValue("id")))
	})
	mux.HandleFunc("POST /v1/approvals/pending/{id}/deny", func(w http.ResponseWriter, r *http.Request) {
		reply(w, nil, svc.Deny(r.PathValue("id")))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, http.StatusNotFound, "not found")
	})
	return mux
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeErr(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			writeErr(w, e.Code, e.Msg)
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if v == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// Serve listens on sockPath and serves h until ctx is cancelled.
func Serve(ctx context.Context, sockPath string, h http.Handler) error {
	ln, err := Listen(sockPath)
	if err != nil {
		return err
	}
	return ServeListener(ctx, ln, h)
}

// Listen creates the socket directory (0700), removes a stale socket, listens
// on sockPath and makes the socket 0600. Connections from any other user are
// closed on accept. It refuses to replace a regular file or a socket that
// another daemon still serves.
func Listen(sockPath string) (net.Listener, error) { return listenUID(sockPath, os.Getuid(), nil) }

// ListenReport is Listen that also reports each rejected peer as a security
// event (report may be nil).
func ListenReport(sockPath string, report events.ReportFunc) (net.Listener, error) {
	return listenUID(sockPath, os.Getuid(), report)
}

func listenUID(sockPath string, uid int, report events.ReportFunc) (net.Listener, error) {
	dir := filepath.Dir(sockPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("control socket dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory, owner-only; it needs the x bit
		return nil, fmt.Errorf("control socket dir: %w", err)
	}
	if fi, err := os.Lstat(sockPath); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("control socket %s exists and is not a socket; remove it", sockPath)
		}
		if c, err := (&net.Dialer{Timeout: time.Second}).DialContext(context.Background(), "unix", sockPath); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("another keyhole daemon is already running on %s", sockPath)
		}
		if err := os.Remove(sockPath); err != nil {
			return nil, fmt.Errorf("remove stale control socket: %w", err)
		}
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("control socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("control socket: %w", err)
	}
	return &peerListener{Listener: ln, uid: uid, report: report}, nil
}

// peerListener closes connections whose peer uid differs from uid.
type peerListener struct {
	net.Listener
	uid    int
	report events.ReportFunc
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uc, ok := c.(*net.UnixConn)
		if !ok {
			_ = c.Close()
			continue
		}
		uid, err := peerUID(uc)
		if err != nil {
			slog.Warn("control: peer credentials unavailable; closing connection", "err", err)
			if l.report != nil {
				l.report(events.ControlPeerUnknown, events.Source{})
			}
			_ = c.Close()
			continue
		}
		if uid != l.uid {
			slog.Warn("control: rejected connection from another user", "uid", uid)
			if l.report != nil {
				l.report(events.ControlOtherUser, events.Source{Detail: strconv.Itoa(uid)})
			}
			_ = c.Close()
			continue
		}
		return c, nil
	}
}

// ServeListener serves h on ln (from Listen) until ctx is cancelled, then
// shuts down and removes the socket.
func ServeListener(ctx context.Context, ln net.Listener, h http.Handler) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}
	done, stop := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-stop:
			return
		}
		// ctx is already done here; keep its values, not its cancellation.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			_ = srv.Close()
		}
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	close(stop)
	_ = ln.Close()
	return err
}
