package testutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

// TestRemoveTestServerDeletesBuildDir: the directory BuildTestServer builds
// into is removed afterwards, so test runs do not fill the temp directory.
func TestRemoveTestServerDeletesBuildDir(t *testing.T) {
	// Removing the build mid-run leaves the once-only build done; reset it
	// so a later run (-count > 1) builds again.
	t.Cleanup(func() {
		RemoveTestServer() // also when the test failed before removing it
		buildOnce, buildPath, buildErr = sync.Once{}, "", nil
	})
	p := BuildTestServer(t)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("built server missing: %v", err)
	}
	RemoveTestServer()
	if _, err := os.Stat(filepath.Dir(p)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("build directory still exists after RemoveTestServer: %v", err)
	}
	RemoveTestServer() // a second call is harmless
}

// fatalTB records Fatalf instead of stopping the test.
type fatalTB struct {
	testing.TB
	msg string
}

func (f *fatalTB) Helper() {}
func (f *fatalTB) Fatalf(format string, args ...any) {
	f.msg = format
}

// TestBuildTestServerRequiresMain: a package that builds the test server
// without testutil.Main in its TestMain fails at once, instead of leaving
// a build in the temp directory on every run.
func TestBuildTestServerRequiresMain(t *testing.T) {
	inMain.Store(false)
	defer inMain.Store(true)
	tb := &fatalTB{TB: t}
	BuildTestServer(tb)
	if !strings.Contains(tb.msg, "testutil.Main") {
		t.Fatalf("Fatalf message = %q, want one naming testutil.Main", tb.msg)
	}
}
