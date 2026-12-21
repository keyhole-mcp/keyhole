package dataplane_test

import (
	"os"
	"testing"

	"github.com/keyhole-mcp/keyhole/internal/testutil"
)

// TestMain removes the test server build when the tests are done.
func TestMain(m *testing.M) { os.Exit(testutil.Main(m)) }
