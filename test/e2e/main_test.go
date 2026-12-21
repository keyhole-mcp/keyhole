//go:build integration

package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

// TestMain removes the keyhole and test server builds when the tests are
// done, so test runs do not fill the temp directory.
func TestMain(m *testing.M) {
	code := testutil.Main(m)
	if binPath != "" {
		_ = os.RemoveAll(filepath.Dir(binPath))
	}
	os.Exit(code)
}
