//go:build linux

package approval

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// systemDirs are the only directories searched for the dialog tools and
// systemctl. The daemon's PATH is never used: it usually holds user-writable
// directories, where a fake dialog that exits 0 would approve every request.
var systemDirs = []string{"/usr/bin", "/bin", "/usr/local/bin", "/run/current-system/sw/bin"}

// sysLookup finds programs in dirs only, and only when the file and its
// directory are owned by root and not group or world writable.
type sysLookup struct {
	dirs []string
	// stat returns the owner uid and mode of a path, following symlinks.
	stat func(string) (uint32, fs.FileMode, error)
}

func defaultSysLookup() sysLookup { return sysLookup{dirs: systemDirs, stat: statOwner} }

func statOwner(p string) (uint32, fs.FileMode, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return 0, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("%s: no owner information", p)
	}
	return st.Uid, fi.Mode(), nil
}

// find returns the symlink-resolved path of the first trusted name in dirs.
func (l sysLookup) find(name string) (string, error) {
	for _, d := range l.dirs {
		p, err := filepath.EvalSymlinks(filepath.Join(d, name))
		if err != nil {
			continue
		}
		if l.trusted(p) {
			return p, nil
		}
	}
	return "", fmt.Errorf("no root-owned %s in %s", name, strings.Join(l.dirs, ", "))
}

// trusted reports whether p is a root-owned executable regular file, not
// group or world writable, in a directory with the same properties.
func (l sysLookup) trusted(p string) bool {
	uid, mode, err := l.stat(p)
	if err != nil || uid != 0 || !mode.IsRegular() || mode.Perm()&0o111 == 0 || mode.Perm()&0o022 != 0 {
		return false
	}
	uid, mode, err = l.stat(filepath.Dir(p))
	return err == nil && uid == 0 && mode.IsDir() && mode.Perm()&0o022 == 0
}
