// Package testutil holds helpers shared by tests in several packages.
package testutil

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

var (
	inMain    atomic.Bool // Main is running the tests
	buildOnce sync.Once
	buildPath string
	buildErr  error
)

// BuildTestServer builds ./internal/testserver once per test binary and
// returns the path of the resulting executable.
func BuildTestServer(t testing.TB) string {
	t.Helper()
	if !inMain.Load() {
		t.Fatalf("BuildTestServer needs func TestMain(m *testing.M) { os.Exit(testutil.Main(m)) } in the package, which removes the build afterwards")
		return ""
	}
	buildOnce.Do(func() {
		root, err := moduleRoot()
		if err != nil {
			buildErr = err
			return
		}
		dir, err := os.MkdirTemp("", "keyhole-testserver-")
		if err != nil {
			buildErr = err
			return
		}
		buildPath = filepath.Join(dir, "testserver")
		cmd := exec.CommandContext(context.Background(), goBinary(), "build", "-o", buildPath, "./internal/testserver")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &buildError{err: err, out: string(out)}
		}
	})
	if buildErr != nil {
		t.Fatalf("build testserver: %v", buildErr)
	}
	return buildPath
}

// RemoveTestServer deletes the directory BuildTestServer built into. Call it
// once the package's tests are done, through Main; the build is not redone
// afterwards.
func RemoveTestServer() {
	if buildPath != "" {
		_ = os.RemoveAll(filepath.Dir(buildPath))
	}
}

// Main runs the package's tests and then removes the test server build, so
// test runs do not leave a copy in the temp directory each time. Use it as
// func TestMain(m *testing.M) { os.Exit(testutil.Main(m)) }.
func Main(m *testing.M) int {
	inMain.Store(true)
	code := m.Run()
	RemoveTestServer()
	return code
}

type buildError struct {
	err error
	out string
}

func (e *buildError) Error() string { return e.err.Error() + ": " + e.out }

func goBinary() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return "go"
}

// ShortTempDir returns a fresh directory, removed at cleanup, whose path is
// short enough to hold a unix socket a few levels down: on macOS it is under
// /tmp, because $TMPDIR there is long and sun_path holds only 104 bytes.
func ShortTempDir(t testing.TB, prefix string) string {
	t.Helper()
	base := ""
	if runtime.GOOS == "darwin" {
		base = "/tmp"
	}
	d, err := os.MkdirTemp(base, prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func moduleRoot() (string, error) {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Abs(filepath.Join(filepath.Dir(file), "..", ".."))
}
