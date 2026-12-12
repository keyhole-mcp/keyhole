//go:build manual

package approval

import "testing"

// TestManualGUI shows a real dialog; click Allow or Deny.
func TestManualGUI(t *testing.T) {
	r := Request{
		Profile: "demo-00000000", ProjectDir: "/home/me/demo", Server: "demo",
		Command: "npx", Args: []string{"-y", "<b>spoof</b>", "pkg"}, Cwd: "/home/me/demo",
		Executable: "/usr/bin/npx", ExecSHA256: "0123456789abcdef0123456789abcdef",
		Refs: []string{"${keyring:demo}"}, Unpinnable: true,
	}
	ok, err := GUI{}.Ask(t.Context(), r)
	t.Logf("allowed=%v err=%v", ok, err)
}
