package testutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestRemoveTestServerDeletesBuildDir: the directory BuildTestServer builds
// into is removed afterwards, so test runs do not fill the temp directory.
func TestRemoveTestServerDeletesBuildDir(t *testing.T) {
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
