package local

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestScanLinuxFallback(t *testing.T) {
	_, root := scanFixture(t, 1, 1)
	path := filepath.Join(root, "tree", "组-000")
	fd, err := openScanSegments(path)
	if err != nil {
		t.Fatal(err)
	}
	unix.Close(fd)
	if err := os.Symlink(root, root+".link"); err != nil {
		t.Fatal(err)
	}
	if fd, err := openScanSegments(filepath.Join(root+".link", "tree", "组-000")); err != unix.ENOTDIR && err != unix.ELOOP {
		if fd >= 0 {
			unix.Close(fd)
		}
		t.Fatalf("ancestor link: %v", err)
	}
}
