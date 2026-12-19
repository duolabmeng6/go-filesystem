package listing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/duolabmeng6/go-filesystem"
)

func TestPageSuffixes(t *testing.T) {
	tree := fstest.MapFS{"a/d/x": {}, "a/z": {}, "a!/y": {}, "a.txt": {}, "甲": {}}
	for _, recursive := range []bool{false, true} {
		want := []string{"a", "a!", "a.txt", "甲"}
		if recursive {
			want = []string{"a", "a/d", "a/d/x", "a/z", "a!", "a!/y", "a.txt", "甲"}
		}
		for _, prefix := range []string{"", "parent/中文"} {
			for _, size := range []int{1, 2, 3, len(want), math.MaxInt, 0} {
				opts := filesystem.ListOptions{Recursive: recursive, PageSize: size}
				offset := 0
				for {
					req, err := New(opts)
					if err != nil {
						t.Fatal(err)
					}
					page, err := req.Read(t.Context(), ".", prefix, func(dir string) ([]os.FileInfo, error) {
						if offset >= 5 && dir == "a" {
							t.Fatal("revisited consumed subtree")
						}
						children, err := fs.ReadDir(tree, dir)
						if err != nil {
							return nil, err
						}
						var list []os.FileInfo
						for _, child := range children {
							info, err := child.Info()
							if err != nil {
								return nil, err
							}
							list = append(list, info)
						}
						slices.Reverse(list)
						return list, nil
					})
					count := len(want) - offset
					if size > 0 {
						count = min(count, size)
					}
					if err != nil || len(page.Items) != count {
						t.Fatalf("opts=%+v page=%+v err=%v", opts, page, err)
					}
					for _, item := range page.Items {
						if item.Path != strings.TrimPrefix(prefix+"/"+want[offset], "/") {
							t.Fatalf("offset %d: %+v", offset, item)
						}
						offset++
					}
					if (page.NextCursor == "") != (offset == len(want)) {
						t.Fatalf("offset=%d page=%+v", offset, page)
					}
					if page.NextCursor == "" {
						break
					}
					opts.Cursor = page.NextCursor
				}
			}
		}
	}
}

type badName struct {
	os.FileInfo
	name string
}

func (v badName) Name() string { return v.name }

func TestReadFailures(t *testing.T) {
	if _, err := New(filesystem.ListOptions{Cursor: "!"}); !errors.Is(err, filesystem.ErrInvalidPath) {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "..", "a/b"} {
		_, err := (Request{}).Read(t.Context(), ".", "", func(string) ([]os.FileInfo, error) { return []os.FileInfo{badName{name: name}}, nil })
		if !errors.Is(err, filesystem.ErrInvalidPath) {
			t.Fatalf("%q: %v", name, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	for range 2 {
		_, err := (Request{}).Read(ctx, ".", "", func(string) ([]os.FileInfo, error) { calls++; cancel(); return nil, nil })
		if !errors.Is(err, context.Canceled) || calls != 1 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
}

func TestScanTree(t *testing.T) {
	for _, n := range []int{0, 1, 999, 1000, 1001, 4097} {
		tree := fstest.MapFS{"a/x": {}, "a/y/deep": {}, "a!/file": {}, "link": {Mode: fs.ModeSymlink}}
		for i := range n {
			tree[fmt.Sprintf("a/y/%05d", i)] = &fstest.MapFile{Data: []byte("data")}
		}
		calls := map[string]int{}
		it := ScanTree(".", "base", func(ctx context.Context, dir string) ([]os.FileInfo, error) {
			calls[dir]++
			children, err := fs.ReadDir(tree, dir)
			if err != nil {
				return nil, err
			}
			var list []os.FileInfo
			for _, child := range children {
				info, err := child.Info()
				if err != nil {
					return nil, err
				}
				list = append(list, info)
			}
			slices.Reverse(list)
			return list, nil
		})
		var got []string
		for {
			v, err := it.Next(t.Context())
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, v.Path)
		}
		if err := it.Close(); err != nil {
			t.Fatal(err)
		}
		var want []string
		if err := fs.WalkDir(tree, ".", func(p string, d fs.DirEntry, err error) error {
			if p != "." {
				want = append(want, "base/"+p)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) || !maps.Equal(calls, map[string]int{".": 1, "a": 1, "a/y": 1, "a!": 1}) {
			t.Fatalf("n=%d got %d want %d calls=%v", n, len(got), len(want), calls)
		}
	}
}

func TestScanTreeStops(t *testing.T) {
	calls := 0
	it := ScanTree(".", "", func(ctx context.Context, dir string) ([]os.FileInfo, error) {
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("remote: %w", io.EOF)
		}
		return []os.FileInfo{probeInfo{"ok", 42}}, nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := it.Next(ctx); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal(err, calls)
	}
	if _, err := it.Next(t.Context()); !errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		t.Fatalf("incomplete directory: %v", err)
	}
	if entry, err := it.Next(t.Context()); err != nil || entry.Path != "ok" || entry.Size != 42 {
		t.Fatal(entry, err)
	}
	if err := it.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := it.Next(t.Context()); err != io.EOF || calls != 2 {
		t.Fatal(err, calls)
	}
}
