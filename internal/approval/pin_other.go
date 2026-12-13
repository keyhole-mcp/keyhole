//go:build !linux && !darwin

package approval

import "os"

// statKey is unavailable here: every request re-hashes the file.
func statKey(os.FileInfo) (fileKey, bool) { return fileKey{}, false }
