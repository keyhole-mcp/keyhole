package approval

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHashFileCachedUntilFileChanges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(p, []byte("one"), 0o700); err != nil {
		t.Fatal(err)
	}
	start := hashReads.Load()
	first, err := hashFile(p)
	if err != nil {
		t.Fatal(err)
	}
	again, err := hashFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Fatal("hash changed for an unchanged file")
	}
	if n := hashReads.Load() - start; n != 1 {
		t.Fatalf("unchanged file read %d times, want 1", n)
	}

	// Same size, same mtime: only ctime (and content) differ.
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond) // let the ctime clock tick
	if err := os.WriteFile(p, []byte("two"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	changed, err := hashFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if changed == first {
		t.Fatal("changed file returned the cached hash")
	}
	if n := hashReads.Load() - start; n != 2 {
		t.Fatalf("changed file not re-read (%d reads)", n)
	}

	// Replaced by another file at the same path (new inode).
	tmp := p + ".new"
	if err := os.WriteFile(tmp, []byte("one"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	if h, err := hashFile(p); err != nil || h != first {
		t.Fatalf("replaced file: %s %v", h, err)
	}
	if n := hashReads.Load() - start; n != 3 {
		t.Fatalf("replaced file not re-read (%d reads)", n)
	}
}
