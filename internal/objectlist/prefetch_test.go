package objectlist

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
)

// Independent delimiter-based reference for the local subtree index.
func delimiterPage(root string, keys []filesystem.Entry) filesystem.Page {
	var page filesystem.Page
	prefix := root
	if root != "" {
		prefix += "/"
	}
	seen := map[string]bool{}
	for _, key := range keys {
		rel, ok := strings.CutPrefix(key.Path, prefix)
		if !ok || rel == "" {
			continue
		}
		name, _, nested := strings.Cut(rel, "/")
		if nested {
			if seen[name] {
				continue
			}
			seen[name] = true
			key = filesystem.Entry{Path: prefix + name, Type: filesystem.EntryDirectory}
		}
		page.Items = append(page.Items, key)
	}
	slices.SortStableFunc(page.Items, func(a, b filesystem.Entry) int {
		if a.Path == b.Path && a.Type != b.Type {
			if a.Type == filesystem.EntryFile {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	return page
}

func TestIndexAgreesWithDelimiter(t *testing.T) {
	names := []string{"dir", "dir/", "dir/.ll-filebrowser-directory", "dir/a/report", "dir/a/", "dir/a.txt", "dir-1/file", "目录/文件", "empty/"}
	for _, root := range []string{"", "nested/根"} {
		for mask := 0; mask < 1<<len(names); mask++ {
			var flat filesystem.Page
			for i, p := range names {
				if mask&(1<<i) == 0 {
					continue
				}
				if root != "" {
					p = root + "/" + p
				}
				flat.Items = append(flat.Items, filesystem.Entry{Type: filesystem.EntryFile, Path: p, Size: int64(i + 1)})
			}
			first := delimiterPage(root, flat.Items)
			pages := indexDirectoryPages(root, "", first, flat)
			if pages == nil {
				t.Fatalf("root %q mask %d rejected", root, mask)
			}
			pending := []string{root}
			for len(pending) > 0 {
				dir := pending[0]
				pending = pending[1:]
				want := delimiterPage(dir, flat.Items)
				key := dir
				got, ok := pages[key]
				if (!ok && dir != root) || !slices.Equal(got.Items, want.Items) {
					t.Fatalf("mask %d dir %q: got %v want %v", mask, dir, got, want)
				}
				delete(pages, key)
				for _, e := range want.Items {
					if e.Type == filesystem.EntryDirectory {
						pending = append(pending, e.Path)
					}
				}
			}
			if len(pages) > 0 {
				t.Fatalf("unreachable pages: %d", len(pages))
			}
		}
	}
}

func TestIndexRejectsPartialOrInconsistentInput(t *testing.T) {
	first := filesystem.Page{Items: []filesystem.Entry{{Path: "root/dir", Type: filesystem.EntryDirectory}}}
	for _, key := range []string{"root/dir/../escape", "root/dir//x", "root2/dir/x", "root/other/x", "root/dir/" + strings.Repeat("d/", 4*defaultPageSize+1) + "file"} {
		if indexDirectoryPages("root", "", first, filesystem.Page{Items: []filesystem.Entry{{Type: filesystem.EntryFile, Path: key}}}) != nil {
			t.Fatalf("indexed inconsistent key of length %d", len(key))
		}
	}
	flat := filesystem.Page{Items: []filesystem.Entry{{Type: filesystem.EntryFile, Path: "root/dir/file"}}, NextCursor: "next"}
	if indexDirectoryPages("root", "", first, flat) != nil {
		t.Fatal("indexed partial page")
	}
}

type searchHTTPError int

func (e searchHTTPError) Error() string       { return "listing failed" }
func (e searchHTTPError) HTTPStatusCode() int { return int(e) }

type recursiveSearchFault struct {
	filesystem.Adapter
	err   error
	calls int
}

func (a *recursiveSearchFault) ListPage(_ context.Context, _ string, opts filesystem.ListOptions) (filesystem.Page, error) {
	if !opts.Recursive {
		panic("expected recursive page")
	}
	a.calls++
	return filesystem.Page{}, a.err
}
func TestSearchBatchErrors(t *testing.T) {
	first := filesystem.Page{}
	for range minPrefetchDirectories {
		first.Items = append(first.Items, filesystem.Entry{Type: filesystem.EntryDirectory})
	}
	a := &recursiveSearchFault{err: searchHTTPError(500)}
	svc := filesystem.NewDisk(a)
	if _, _, err := prefetchDirectories(t.Context(), svc, "", "", first, 1); err != nil || a.calls != 0 {
		t.Fatal("short tail enumerated")
	}
	if _, _, err := prefetchDirectories(t.Context(), svc, "", "", first, 0); !errors.Is(err, a.err) {
		t.Fatal(err)
	}
	a.err = searchHTTPError(403)
	if pages, _, err := prefetchDirectories(t.Context(), svc, "", "", first, 0); err != nil || pages != nil || a.calls != 2 {
		t.Fatalf("delimiter-only policy: %v %v", pages, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := prefetchDirectories(ctx, svc, "", "", first, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type recursivePages struct {
	filesystem.Adapter
	responses []filesystem.Page
	fault     error
	calls     int
}

func (a *recursivePages) ListPage(_ context.Context, root string, opts filesystem.ListOptions) (filesystem.Page, error) {
	if root != "root" || !opts.Recursive || opts.PageSize != defaultPageSize {
		panic("unexpected request scope")
	}
	if a.calls == 0 && opts.Cursor != "" || a.calls > 0 && opts.Cursor != a.responses[a.calls-1].NextCursor {
		panic("wrong continuation token")
	}
	a.calls++
	if a.calls > len(a.responses) {
		return filesystem.Page{}, a.fault
	}
	return a.responses[a.calls-1], nil
}

func TestRecursivePageBoundaries(t *testing.T) {
	var keys []filesystem.Entry
	for i := range 1100 {
		keys = append(keys, filesystem.Entry{Path: fmt.Sprintf("root/dir-%04d/report", i), Type: filesystem.EntryFile})
	}
	root := delimiterPage("root", keys)
	first := filesystem.Page{Items: root.Items[:1000], NextCursor: "delimiter"}
	left := filesystem.Page{Items: keys[:1000], NextCursor: "recursive"}
	right := filesystem.Page{Items: keys[1000:]}
	for _, tc := range []struct {
		name        string
		pages       []filesystem.Page
		fault, want error
		count       int
		complete    bool
	}{
		{"complete", []filesystem.Page{left, right}, nil, nil, 2, true},
		{"denied", []filesystem.Page{left}, searchHTTPError(403), nil, 2, false},
		{"remote", []filesystem.Page{left}, searchHTTPError(500), searchHTTPError(500), 2, false},
		{"canceled", []filesystem.Page{left}, context.Canceled, context.Canceled, 2, false},
		{"loop", []filesystem.Page{left, {NextCursor: "recursive"}}, nil, filesystem.ErrPaginationCursorLoop, 2, false},
		{"overlap", []filesystem.Page{left, {Items: keys[999:]}}, nil, nil, 2, false},
		{"budget", []filesystem.Page{left, {NextCursor: "b"}, {NextCursor: "c"}, {NextCursor: "d"}}, searchHTTPError(500), nil, 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &recursivePages{responses: tc.pages, fault: tc.fault}
			svc := filesystem.NewDisk(a)
			pages, _, err := prefetchDirectories(t.Context(), svc, "root", "", first, 0)
			if !errors.Is(err, tc.want) || a.calls != tc.count || (pages != nil) != tc.complete {
				t.Fatalf("calls=%d indexed=%d err=%v", a.calls, len(pages), err)
			}
			if !tc.complete {
				return
			}
			if _, present := pages["root"]; present {
				t.Fatal("replaced the provider's paginated root")
			}
			for _, key := range keys {
				got := pages[path.Dir(key.Path)]
				if len(got.Items) != 1 || got.Items[0] != key {
					t.Fatalf("missing %q", key.Path)
				}
			}
		})
	}
}

func TestIndexRespectsRemoteDirectoryBoundaries(t *testing.T) {
	for _, count := range []int{defaultPageSize - 1, defaultPageSize, defaultPageSize + 1} {
		keys := []filesystem.Entry{{Path: "base/items/", Type: filesystem.EntryFile}, {Path: "base/other/match", Type: filesystem.EntryFile}}
		for i := range count {
			keys = append(keys, filesystem.Entry{Path: fmt.Sprintf("base/items/%04d", i), Type: filesystem.EntryFile})
		}
		first := delimiterPage("base", keys)
		flat := filesystem.Page{Items: keys}
		pages := indexDirectoryPages("base", "", first, flat)
		if _, ok := pages["base/items"]; ok != (count < defaultPageSize) {
			t.Fatalf("indexed %d children: %v", count, ok)
		}
		if got := pages["base/other"]; len(got.Items) != 1 || got.Items[0] != keys[1] {
			t.Fatalf("unrelated subtree changed: %v", got)
		}
	}
}

func TestPrefetchResumesWithoutReplacingRoot(t *testing.T) {
	var keys []filesystem.Entry
	for i := range 600 {
		keys = append(keys, filesystem.Entry{Path: fmt.Sprintf("root/d%03d/report", i), Type: filesystem.EntryFile})
	}
	root := delimiterPage("root", keys)
	for _, next := range []string{"", "another"} {
		for _, offset := range []int{0, 35, 36, 37, 519, 520, 521, 536} {
			current := filesystem.Page{Items: root.Items[64:], NextCursor: next}
			a := &recursivePages{responses: []filesystem.Page{{Items: keys}}}
			pages, attempted, err := prefetchDirectories(t.Context(), filesystem.NewDisk(a), "root", "delimiter", current, offset)
			expected := 0
			if remaining := len(current.Items) - offset; remaining >= 16 {
				expected = 1
			}
			if err != nil || attempted != (expected == 1) || a.calls != expected || len(pages) != expected*len(keys) {
				t.Fatalf("next=%q offset=%d calls=%d pages=%d err=%v", next, offset, a.calls, len(pages), err)
			}
			if _, ok := pages["root"]; ok {
				t.Fatal("replaced a paginated root")
			}
			for _, child := range current.Items[offset:] {
				if expected != 0 && !slices.Equal(pages[child.Path].Items, delimiterPage(child.Path, keys).Items) {
					t.Fatalf("invalid child %q", child.Path)
				}
			}
		}
	}
}

func TestTailCompleteness(t *testing.T) {
	var keys []filesystem.Entry
	for i := range 16 {
		keys = append(keys, filesystem.Entry{Path: fmt.Sprintf("root/中文-%02d/", i), Type: filesystem.EntryFile})
	}
	current := delimiterPage("root", keys)
	if len(current.Items) != 16 {
		t.Fatal("invalid fixture")
	}
	for _, tc := range []struct {
		name     string
		pages    []filesystem.Page
		err      error
		complete bool
	}{
		{"markers", []filesystem.Page{{Items: keys}}, nil, true},
		{"truncated", []filesystem.Page{{Items: keys, NextCursor: "next"}}, nil, false},
		{"missing", []filesystem.Page{{Items: keys[1:]}}, nil, false},
		{"remote", nil, searchHTTPError(500), false},
		{"cancel", nil, context.Canceled, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &recursivePages{responses: tc.pages, fault: tc.err}
			pages, attempted, err := prefetchDirectories(t.Context(), filesystem.NewDisk(a), "root", "cursor", current, 0)
			if !attempted || !errors.Is(err, tc.err) || a.calls != 1 || (pages != nil) != tc.complete {
				t.Fatalf("calls=%d indexed=%d attempted=%v err=%v", a.calls, len(pages), attempted, err)
			}
		})
	}
}

func FuzzTailStartIncludesMarkersAndDescendants(f *testing.F) {
	f.Add("a.b", "a", "")
	f.Add("中文", "中文-1", "嵌套/文件")
	f.Add("z", "a", "file")
	f.Fuzz(func(t *testing.T, a, b, suffix string) {
		items := []filesystem.Entry{{Path: a, Type: filesystem.EntryDirectory}, {Path: b, Type: filesystem.EntryDirectory}}
		start := firstDirectory("", items)
		if start == "" {
			return
		}
		if start != min(a, b) {
			t.Fatalf("wrong start %q", start)
		}
		for _, name := range []string{a, b} {
			if start >= name+"/" || start >= name+"/"+suffix {
				t.Fatalf("excluded %q", name)
			}
		}
	})
}
