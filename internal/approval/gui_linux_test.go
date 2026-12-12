//go:build linux

package approval

import (
	"errors"
	"testing"
)

func TestPickLinuxDialog(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	has := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, x := range names {
				if x == n {
					return "/bin/" + n, nil
				}
			}
			return "", errors.New("nf")
		}
	}
	if _, _, err := pickLinuxDialog(env(nil), has("zenity")); !errors.Is(err, ErrNoGUI) {
		t.Fatal("no display should be ErrNoGUI")
	}
	if _, _, err := pickLinuxDialog(env(map[string]string{"DISPLAY": ":0"}), has()); !errors.Is(err, ErrNoGUI) {
		t.Fatal("no tool should be ErrNoGUI")
	}
	n, _, err := pickLinuxDialog(env(map[string]string{"WAYLAND_DISPLAY": "w"}), has("kdialog", "zenity"))
	if err != nil || n != "zenity" {
		t.Fatal(n, err)
	}
	n, _, err = pickLinuxDialog(env(map[string]string{"DISPLAY": ":0"}), has("kdialog"))
	if err != nil || n != "kdialog" {
		t.Fatal(n, err)
	}
}
