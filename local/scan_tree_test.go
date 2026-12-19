package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
)

func scanFixture(t testing.TB, folders, files int) (*filesystem.Disk, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "root")
	disk, err := NewDisk(Config{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	for i := range folders {
		dir := filepath.Join(root, "tree", fmt.Sprintf("组-%03d", i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for j := range files {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("item-%05d", j)), []byte("data"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return disk, root
}

func TestScanTreePageEquivalence(t *testing.T) {
	disk, root := scanFixture(t, 5, 205)
	for _, name := range []string{"组-000.txt", "组-000!", "组-000/empty", "组-000/first/nested"} {
		if err := os.MkdirAll(filepath.Join(root, "tree", name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, prefix := range []string{"", "tree", "tree/组-000", "tree/组-000/empty"} {
		for _, size := range []int{37, 1000, 2048} {
			ctx := t.Context()
			want, err := disk.List(ctx, prefix, filesystem.WithRecursive(true), filesystem.WithPageSize(size))
			if err != nil {
				t.Fatal(err)
			}
			got, err := disk.ScanTree(ctx, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; ; i++ {
				a, errA := want.Next(ctx)
				b, errB := got.Next(ctx)
				if errA == io.EOF && errB == io.EOF {
					break
				}
				if errA != nil || errB != nil || !reflect.DeepEqual(a, b) {
					t.Fatalf("prefix=%q size=%d i=%d: %v %v / %v %v", prefix, size, i, a, errA, b, errB)
				}
			}
			want.Close()
			got.Close()
		}
	}
}

func TestScanTreeRechecksDirectoryAfterPause(t *testing.T) {
	disk, root := scanFixture(t, 1, 1)
	ctx := t.Context()
	it, err := disk.ScanTree(ctx, "tree")
	if err != nil {
		t.Fatal(err)
	}
	defer it.Close()
	entry, err := it.Next(ctx)
	if err != nil || entry.Type != filesystem.EntryDirectory {
		t.Fatal(entry, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := it.Next(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	dir := filepath.Join(root, entry.Path)
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Skip(err)
	}
	if child, err := it.Next(ctx); !errors.Is(err, filesystem.ErrInvalidPath) {
		t.Fatalf("unexpected child after directory replacement: %v %v", child, err)
	}
	if err := it.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := it.Next(ctx); err != io.EOF {
		t.Fatal(err)
	}
}

func BenchmarkLocalTree(b *testing.B) {
	for _, folders := range []int{1, 64} {
		b.Run(fmt.Sprintf("dirs%d", folders), func(b *testing.B) {
			const files = 8192
			disk, _ := scanFixture(b, folders, files/folders)
			for _, single := range []bool{false, true} {
				b.Run(fmt.Sprintf("scan%t", single), func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						var it filesystem.EntryIterator
						var err error
						if single {
							it, err = disk.ScanTree(b.Context(), "tree")
						} else {
							it, err = disk.List(b.Context(), "tree", filesystem.WithRecursive(true))
						}
						if err != nil {
							b.Fatal(err)
						}
						n := 0
						for {
							_, err := it.Next(b.Context())
							if err == io.EOF {
								break
							}
							if err != nil {
								b.Fatal(err)
							}
							n++
						}
						if err := it.Close(); err != nil || n != files+folders {
							b.Fatal(n, err)
						}
					}
				})
			}
		})
	}
}

func TestScanTreeRejectsReplacedRootAndLinks(t *testing.T) {
	for _, replaceRoot := range []bool{false, true} {
		disk, root := scanFixture(t, 1, 1)
		it, err := disk.ScanTree(t.Context(), "tree")
		if err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		link := filepath.Join(root, "tree", "link")
		if replaceRoot {
			if _, err := it.Next(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(outside, "tree", "组-000"), 0700); err != nil {
				t.Fatal(err)
			}
			link = root
			saved := root + "-original"
			if err := os.Rename(root, saved); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(outside, link); err != nil {
			t.Skip(err)
		}
		if child, err := it.Next(t.Context()); !errors.Is(err, filesystem.ErrInvalidPath) {
			t.Fatalf("replaceRoot=%v: %v %v", replaceRoot, child, err)
		}
		it.Close()
	}
}
