package webdav

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duolabmeng6/go-filesystem"
	xwebdav "golang.org/x/net/webdav"
)

func TestRecursiveResumeSkipsFinishedSubtrees(t *testing.T) {
	ctx := t.Context()
	fs := xwebdav.NewMemFS()
	for i := range 400 {
		dir := fmt.Sprintf("/dir-%03d", i)
		for _, name := range []string{dir, dir + "/child"} {
			if err := fs.Mkdir(ctx, name, 0755); err != nil {
				t.Fatal(err)
			}
		}
	}
	h := &xwebdav.Handler{Prefix: "/dav", FileSystem: fs, LockSystem: xwebdav.NewMemLS()}
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		h.ServeHTTP(w, r)
	}))
	defer server.Close()
	adapter, err := NewFactory()(ctx, filesystem.DiskConfig{Options: map[string]any{"url": server.URL + "/dav/"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		cursor string
		want   []string
		budget int64
	}{
		{"dir-398/child", []string{"dir-399", "dir-399/child"}, 5},
		{"dir-399", []string{"dir-399/child"}, 3},
		{"dir-399/child", nil, 3},
		{"dir-398.z", []string{"dir-399", "dir-399/child"}, 3},
	} {
		calls.Store(0)
		start := time.Now()
		page, err := adapter.ListPage(ctx, "", filesystem.ListOptions{Recursive: true, Cursor: base64.RawURLEncoding.EncodeToString([]byte(tc.cursor))})
		t.Logf("after %s: %d PROPFIND, %v", tc.cursor, calls.Load(), time.Since(start))
		if err != nil || page.NextCursor != "" || len(page.Items) != len(tc.want) {
			t.Fatalf("after %s: %+v %v", tc.cursor, page, err)
		}
		for i, want := range tc.want {
			if page.Items[i].Path != want {
				t.Fatalf("item %d: got %q want %q", i, page.Items[i].Path, want)
			}
		}
		if calls.Load() > tc.budget {
			t.Errorf("visited completed siblings: %d requests, want <=%d", calls.Load(), tc.budget)
		}
	}
}

func TestEveryCursorResumesAtExactSuffix(t *testing.T) {
	ctx := t.Context()
	fs := xwebdav.NewMemFS()
	var all []string
	for _, root := range []string{"a", "a-b", "a.txt", "a0", "目录", "目录.txt"} {
		for _, suffix := range []string{"", "/child", "/child/nested", "/child.txt", "/z"} {
			name := root + suffix
			if err := fs.Mkdir(ctx, "/"+name, 0755); err != nil {
				t.Fatal(err)
			}
			all = append(all, name)
		}
	}
	server := httptest.NewServer(&xwebdav.Handler{Prefix: "/dav", FileSystem: fs, LockSystem: xwebdav.NewMemLS()})
	defer server.Close()
	a, err := NewFactory()(ctx, filesystem.DiskConfig{Options: map[string]any{"url": server.URL + "/dav/"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= len(all); i++ {
		cursor := ""
		if i > 0 {
			cursor = base64.RawURLEncoding.EncodeToString([]byte(all[i-1]))
		}
		for _, size := range []int{1, 4, 31} {
			page, err := a.ListPage(ctx, "", filesystem.ListOptions{Cursor: cursor, PageSize: size, Recursive: true})
			if err != nil {
				t.Fatal(err)
			}
			var paths []string
			for _, item := range page.Items {
				paths = append(paths, item.Path)
			}
			end := min(i+size, len(all))
			next := ""
			if end < len(all) {
				next = base64.RawURLEncoding.EncodeToString([]byte(all[end-1]))
			}
			if !slices.Equal(paths, all[i:end]) || page.NextCursor != next {
				t.Fatalf("offset %d size %d: got %v next %q, want %v next %q", i, size, paths, page.NextCursor, all[i:end], next)
			}
		}
	}
}

func TestDirectoryPageRejectsAmbiguousMembers(t *testing.T) {
	for _, bad := range []string{"/dav/root/%61", "/dav/root/z/z", "/dav/other/z", "/dav/root/a/"} {
		t.Run(bad, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(207)
				fmt.Fprint(w, "<multistatus xmlns=\"DAV:\">")
				for _, href := range []string{"/dav/root/a", "/dav/root/b", bad} {
					fmt.Fprintf(w, "<response><href>%s</href><propstat><status>HTTP/1.1 200 OK</status><prop><resourcetype/></prop></propstat></response>", href)
				}
				fmt.Fprint(w, "</multistatus>")
			}))
			defer server.Close()
			a, err := NewFactory()(t.Context(), filesystem.DiskConfig{Options: map[string]any{"url": server.URL + "/dav/"}})
			if err != nil {
				t.Fatal(err)
			}
			for _, recursive := range []bool{true, false} {
				for _, size := range []int{1, 2, 4} {
					page, err := a.ListPage(t.Context(), "root", filesystem.ListOptions{Recursive: recursive, PageSize: size})
					if err == nil || len(page.Items) > 0 || page.NextCursor != "" {
						t.Errorf("size=%d recursive=%t returned ambiguous page %+v err=%v", size, recursive, page, err)
					}
				}
			}
		})
	}
}

func TestChangingPageSizePreservesWebDAVEntries(t *testing.T) {
	const modified = "Thu, 01 Jan 2026 00:00:00 GMT"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dav/root" || r.Header.Get("Depth") != "1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(207)
		fmt.Fprint(w, `<multistatus xmlns="DAV:">`)
		for i := 12; i >= 0; i-- {
			fmt.Fprintf(w, `<response><href>/dav/root/%%E7%%94%%B2-%02d</href><propstat><prop><resourcetype/><getcontentlength>%d</getcontentlength><getlastmodified>%s</getlastmodified></prop><status>HTTP/1.1 200 OK</status></propstat></response>`, i, i, modified)
		}
		fmt.Fprint(w, "</multistatus>")
	}))
	defer server.Close()
	a, err := NewFactory()(t.Context(), filesystem.DiskConfig{Options: map[string]any{"url": server.URL + "/dav/"}})
	if err != nil {
		t.Fatal(err)
	}
	scoped, err := filesystem.Scoped(filesystem.ReadOnly(a), "root")
	if err != nil {
		t.Fatal(err)
	}
	disk := filesystem.NewDisk(scoped)
	for first := 1; first <= 13; first++ {
		opts := []filesystem.ListOption{filesystem.WithPageSize(first)}
		offset := 0
		for {
			page, err := disk.ListPage(t.Context(), "", opts...)
			if err != nil || len(page.Items) == 0 {
				t.Fatalf("first %d offset %d: %+v %v", first, offset, page, err)
			}
			for _, entry := range page.Items {
				if entry.Path != fmt.Sprintf("甲-%02d", offset) || entry.Type != filesystem.EntryFile || entry.Size != int64(offset) || entry.LastModified.UTC().Format(http.TimeFormat) != modified {
					t.Fatalf("offset %d: %+v", offset, entry)
				}
				offset++
			}
			if page.NextCursor == "" {
				break
			}
			opts = []filesystem.ListOption{filesystem.WithPageSize(2 * first), filesystem.WithCursor(page.NextCursor)}
		}
		if offset != 13 {
			t.Fatalf("first %d got %d", first, offset)
		}
	}
}
