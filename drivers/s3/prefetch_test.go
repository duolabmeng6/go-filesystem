package s3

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
func s3DelimiterPage(root string, keys []filesystem.Entry) filesystem.Page {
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

func TestS3IndexAgreesWithDelimiter(t *testing.T) {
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
			first := s3DelimiterPage(root, flat.Items)
			pages := indexDirectoryPages(root, first, flat)
			if pages == nil {
				t.Fatalf("root %q mask %d rejected", root, mask)
			}
			pending := []string{root}
			for len(pending) > 0 {
				dir := pending[0]
				pending = pending[1:]
				want := s3DelimiterPage(dir, flat.Items)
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

func TestS3IndexRejectsPartialOrInconsistentInput(t *testing.T) {
	first := filesystem.Page{Items: []filesystem.Entry{{Path: "root/dir", Type: filesystem.EntryDirectory}}}
	for _, key := range []string{"root/dir/../escape", "root/dir//x", "root2/dir/x", "root/other/x", "root/dir/" + strings.Repeat("d/", 4*defaultPageSize+1) + "file"} {
		if indexDirectoryPages("root", first, filesystem.Page{Items: []filesystem.Entry{{Type: filesystem.EntryFile, Path: key}}}) != nil {
			t.Fatalf("indexed inconsistent key of length %d", len(key))
		}
	}
	flat := filesystem.Page{Items: []filesystem.Entry{{Type: filesystem.EntryFile, Path: "root/dir/file"}}, NextCursor: "next"}
	if indexDirectoryPages("root", first, flat) != nil {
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
func TestS3SearchBatchErrors(t *testing.T) {
	first := filesystem.Page{}
	for range minPrefetchDirectories {
		first.Items = append(first.Items, filesystem.Entry{Type: filesystem.EntryDirectory})
	}
	a := &recursiveSearchFault{err: searchHTTPError(500)}
	svc := filesystem.NewDisk(a)
	if _, err := prefetchDirectories(t.Context(), svc, "", first, 1); err != nil || a.calls != 0 {
		t.Fatal("short tail enumerated")
	}
	if _, err := prefetchDirectories(t.Context(), svc, "", first, 0); !errors.Is(err, a.err) {
		t.Fatal(err)
	}
	a.err = searchHTTPError(403)
	if pages, err := prefetchDirectories(t.Context(), svc, "", first, 0); err != nil || pages != nil || a.calls != 2 {
		t.Fatalf("delimiter-only policy: %v %v", pages, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := prefetchDirectories(ctx, svc, "", first, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type s3RecursivePages struct {
	filesystem.Adapter
	responses []filesystem.Page
	fault     error
	calls     int
}

func (a *s3RecursivePages) ListPage(_ context.Context, root string, opts filesystem.ListOptions) (filesystem.Page, error) {
	if root != "root" || !opts.Recursive || opts.PageSize != defaultPageSize {
		panic("unexpected request scope")
	}
	if a.calls > 0 && opts.Cursor != a.responses[a.calls-1].NextCursor {
		panic("wrong continuation token")
	}
	a.calls++
	if a.calls > len(a.responses) {
		return filesystem.Page{}, a.fault
	}
	return a.responses[a.calls-1], nil
}

func TestS3RecursivePageBoundaries(t *testing.T) {
	var keys []filesystem.Entry
	for i := range 1100 {
		keys = append(keys, filesystem.Entry{Path: fmt.Sprintf("root/dir-%04d/report", i), Type: filesystem.EntryFile})
	}
	root := s3DelimiterPage("root", keys)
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
			a := &s3RecursivePages{responses: tc.pages, fault: tc.fault}
			svc := filesystem.NewDisk(a)
			pages, err := prefetchDirectories(t.Context(), svc, "root", first, 0)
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

func TestS3IndexRespectsRemoteDirectoryBoundaries(t *testing.T) {
	for _, count := range []int{defaultPageSize - 1, defaultPageSize, defaultPageSize + 1} {
		keys := []filesystem.Entry{{Path: "base/items/", Type: filesystem.EntryFile}, {Path: "base/other/match", Type: filesystem.EntryFile}}
		for i := range count {
			keys = append(keys, filesystem.Entry{Path: fmt.Sprintf("base/items/%04d", i), Type: filesystem.EntryFile})
		}
		first := s3DelimiterPage("base", keys)
		flat := filesystem.Page{Items: keys}
		pages := indexDirectoryPages("base", first, flat)
		if _, ok := pages["base/items"]; ok != (count < defaultPageSize) {
			t.Fatalf("indexed %d children: %v", count, ok)
		}
		if got := pages["base/other"]; len(got.Items) != 1 || got.Items[0] != keys[1] {
			t.Fatalf("unrelated subtree changed: %v", got)
		}
	}
}

func TestPrefetchDirectoriesScopedDisk(t *testing.T) {
	c := newMockClient()
	for i := range 1100 {
		c.objects[fmt.Sprintf("sandbox/root/dir-%04d/test.txt", i)] = mockObject{data: []byte("abc")}
	}
	c.objects["outside/root/private.txt"] = mockObject{}
	d := batchDisk(t, c)
	first, err := d.ListPage(t.Context(), "root")
	if err != nil || first.NextCursor == "" {
		t.Fatalf("expected remote pagination: %v", err)
	}
	pages, err := PrefetchDirectories(t.Context(), d, "root", first, 0)
	if err != nil || len(pages) != 1100 {
		t.Fatalf("indexed %d directories: %v", len(pages), err)
	}
	for dir, page := range pages {
		if !strings.HasPrefix(dir, "root/dir-") || len(page.Items) != 1 || page.Items[0].Path != dir+"/test.txt" || page.Items[0].Size != 3 {
			t.Fatalf("unexpected scope or metadata: %s %v", dir, page)
		}
	}
	if _, err := PrefetchDirectories(t.Context(), d, "root", first, -1); err == nil {
		t.Fatal("accepted negative offset")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := PrefetchDirectories(ctx, d, "root", first, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
