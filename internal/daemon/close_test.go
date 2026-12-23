package daemon

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/keyhole-mcp/keyhole/internal/control"
)

func TestOpsRejectedAfterClose(t *testing.T) {
	d := &daemon{live: map[string]*live{}, locks: map[string]*sync.Mutex{}}
	d.closeAll()
	var ce *control.Error
	if _, err := d.Apply(context.Background(), "x", control.ApplyRequest{}); !errors.As(err, &ce) || ce.Code != http.StatusServiceUnavailable {
		t.Fatalf("apply: %v", err)
	}
	if err := d.Remove("x"); !errors.As(err, &ce) || ce.Code != http.StatusServiceUnavailable {
		t.Fatalf("remove: %v", err)
	}
	if err := d.SetHarnesses("x", nil); !errors.As(err, &ce) || ce.Code != http.StatusServiceUnavailable {
		t.Fatalf("set managed: %v", err)
	}
	if ids, err := d.Prune(); err == nil || len(ids) != 0 {
		t.Fatalf("prune: %v %v", ids, err)
	}
}

func TestCloseWaitsForRunningOps(t *testing.T) {
	d := &daemon{live: map[string]*live{}, locks: map[string]*sync.Mutex{}}
	end, err := d.begin()
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { d.closeAll(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("closeAll returned while an operation was running")
	case <-time.After(100 * time.Millisecond):
	}
	end()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("closeAll did not return")
	}
}
