//go:build !integration

package config

import (
	"strings"
	"testing"
)

// Release builds must refuse the test-only [testing] table.
func TestTestingTableRejectedInNormalBuild(t *testing.T) {
	for _, body := range []string{
		"[testing]\nfake_approver = \"allow\"\n",
		"[testing]\n",
	} {
		_, err := Load(write(t, body))
		if err == nil {
			t.Fatalf("%q: want error", body)
		}
		if !strings.Contains(err.Error(), "-tags integration") {
			t.Errorf("%q: error should explain the integration tag: %v", body, err)
		}
	}
}
