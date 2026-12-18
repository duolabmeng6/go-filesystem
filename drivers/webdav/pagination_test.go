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
