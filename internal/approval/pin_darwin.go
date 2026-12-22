//go:build darwin

package approval

import (
	"os"
	"syscall"
)

func statKey(fi os.FileInfo) (fileKey, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileKey{}, false
	}
	return fileKey{
		// dev is compared for identity only; sign extension maps equal values equally.
		dev: uint64(st.Dev), ino: st.Ino, size: st.Size, //nolint:gosec // G115: see above
		mtime: st.Mtimespec.Nano(), ctime: st.Ctimespec.Nano(),
	}, true
}
