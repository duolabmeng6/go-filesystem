//go:build darwin || linux

package local

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
)

func TestScanBatchPinnedDirectory(t *testing.T) {
	_, root := scanFixture(t, 1, 1)
	a, err := New(Config{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := a.openScanDirectory("tree/组-000")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(root, "saved")
	if err := os.Rename(dir.Name(), old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir.Name(), 0700); err != nil {
		t.Fatal(err)
	}
	name := entries[0].Name()
	replacement := filepath.Join(dir.Name(), name)
	if err := os.WriteFile(replacement, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	items, _, err := a.scanBatch(t.Context(), dir, nil, entries)
	if err != nil || len(items) != 1 || items[0].Size() != 4 {
		t.Fatalf("original item: %v, %v", items, err)
	}
	original := filepath.Join(old, name)
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, original); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.scanBatch(t.Context(), dir, nil, entries); !errors.Is(err, filesystem.ErrInvalidPath) {
		t.Fatalf("changed item: %v", err)
	}
}

func TestScanRejectsLinksAtEveryLevel(t *testing.T) {
	for _, level := range []string{"", "tree", "tree/组-000"} {
		t.Run("root/"+level, func(t *testing.T) {
			_, root := scanFixture(t, 1, 1)
			a, err := New(Config{Root: root})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, level)
			if err := os.Rename(path, path+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path+".saved", path); err != nil {
				t.Fatal(err)
			}
			if dir, err := a.openScanDirectory("tree/组-000"); !errors.Is(err, filesystem.ErrInvalidPath) {
				if dir != nil {
					dir.Close()
				}
				t.Fatalf("link at %q: %v", level, err)
			}
		})
	}
}
