package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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
	disk, root := scanFixture(t, 5, scanBatchSize+1)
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

func BenchmarkWideScan(b *testing.B) {
	const files = 8192
	disk, _ := scanFixture(b, 1, files)
	for _, count := range []int{1, files} {
		b.Run(fmt.Sprintf("take%d", count), func(b *testing.B) {
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				it, err := disk.ScanTree(ctx, "tree/组-000")
				if err != nil {
					b.Fatal(err)
				}
				for range count {
					if _, err := it.Next(ctx); err != nil {
						b.Fatal(err)
					}
				}
				if err := it.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestScanTreeBatchResume(t *testing.T) {
	for _, change := range []string{"missing", "directory-link", "file-link", "replacement"} {
		t.Run(change, func(t *testing.T) {
			disk, root := scanFixture(t, 1, scanBatchSize+1)
			ctx := t.Context()
			const prefix = "tree/组-000"
			it, err := disk.ScanTree(ctx, prefix)
			if err != nil {
				t.Fatal(err)
			}
			defer it.Close()
			for range scanBatchSize {
				if _, err := it.Next(ctx); err != nil {
					t.Fatal(err)
				}
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := it.Next(cancelled); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			last := fmt.Sprintf("%s/item-%05d", prefix, scanBatchSize)
			target := filepath.Join(root, last)
			if change == "directory-link" || change == "replacement" {
				target = filepath.Join(root, prefix)
			}
			if err := os.Rename(target, target+".saved"); err != nil {
				t.Fatal(err)
			}
			want := filesystem.ErrNotFound
			if change == "replacement" {
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
				want = filesystem.ErrInvalidPath
			} else if change != "missing" {
				if err := os.Symlink(target+".saved", target); err != nil {
					t.Skip(err)
				}
				want = filesystem.ErrInvalidPath
			}
			if _, err := it.Next(ctx); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			if change != "missing" {
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(target+".saved", target); err != nil {
				t.Fatal(err)
			}
			if e, err := it.Next(ctx); err != nil || e.Path != last {
				t.Fatal(e, err)
			}
			if _, err := it.Next(ctx); err != io.EOF {
				t.Fatal(err)
			}
		})
	}
}

func BenchmarkLocalMetadata(b *testing.B) {
	for _, depth := range []int{0, 8, 32} {
		root := b.TempDir()
		a, err := New(Config{Root: root})
		if err != nil {
			b.Fatal(err)
		}
		dir := strings.Repeat("层/", depth)
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			b.Fatal(err)
		}
		name := dir + "item.txt"
		if err := os.WriteFile(filepath.Join(root, name), []byte("data"), 0600); err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("stat%d", depth), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				info, err := a.Stat(b.Context(), name)
				if err != nil || info.Size != 4 {
					b.Fatal(info, err)
				}
			}
		})
		b.Run(fmt.Sprintf("scan%d", depth), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				it, err := a.ScanTree(b.Context(), "")
				if err != nil {
					b.Fatal(err)
				}
				var last filesystem.Entry
				for range depth + 1 {
					last, err = it.Next(b.Context())
					if err != nil {
						b.Fatal(err)
					}
				}
				if _, err := it.Next(b.Context()); err != io.EOF || last.Path != name || last.Size != 4 {
					b.Fatal(last, err)
				}
				if err := it.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestLocalReplacedAncestor(t *testing.T) {
	for _, dir := range []string{"", "tree", "tree/组-000"} {
		t.Run("replace/"+dir, func(t *testing.T) {
			disk, root := scanFixture(t, 1, 1)
			ctx := t.Context()
			a := disk.Adapter().(*Adapter)
			const file = "tree/组-000/item-00000"
			target := filepath.Join(root, dir)
			saved := target + ".saved"
			if err := os.Rename(target, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(saved, target); err != nil {
				t.Skip(err)
			}
			check := func(op string, err error) {
				if !errors.Is(err, filesystem.ErrInvalidPath) {
					t.Errorf("%s accepted replaced ancestor: %v", op, err)
				}
			}
			_, err := a.Stat(ctx, file)
			check("stat", err)
			_, err = a.Exists(ctx, file)
			check("exists", err)
			_, err = a.GetVisibility(ctx, file)
			check("visibility", err)
			for _, recursive := range []bool{false, true} {
				_, err = a.ListPage(ctx, dir, filesystem.ListOptions{Recursive: recursive})
				check("list", err)
			}
			check("write", a.Write(ctx, file, strings.NewReader("new"), filesystem.DefaultWriteOptions()))
			check("chmod", a.SetVisibility(ctx, file, filesystem.VisibilityPublic))
			check("mkdir", a.MakeDirectory(ctx, "tree/组-000/new", filesystem.DirectoryOptions{}))
			check("delete", a.Delete(ctx, file))
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(saved, target); err != nil {
				t.Fatal(err)
			}
			if info, err := a.Stat(ctx, file); err != nil || info.Size != 4 {
				t.Fatal(info, err)
			}
		})
	}
}
