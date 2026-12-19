package webdav

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
	dav "golang.org/x/net/webdav"
)

func parentFixture(t testing.TB, depth int) (*Adapter, *atomic.Int64) {
	t.Helper()
	fs := dav.NewMemFS()
	for i := 1; i <= depth; i++ {
		if err := fs.Mkdir(t.Context(), strings.Repeat("/层", i), 0755); err != nil {
			t.Fatal(err)
		}
	}
	h := &dav.Handler{FileSystem: fs, LockSystem: dav.NewMemLS()}
	var count atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	base, err := ParseURL(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &Adapter{base: base, client: server.Client()}, &count
}

func TestParentRequestBudget(t *testing.T) {
	for depth := 1; depth <= 10; depth++ {
		for existing := 0; existing <= depth; existing++ {
			t.Run(fmt.Sprintf("%d/%d", depth, existing), func(t *testing.T) {
				a, n := parentFixture(t, existing)
				dir := strings.TrimPrefix(strings.Repeat("/层", depth), "/")
				ctx := t.Context()
				if err := a.MakeDirectory(ctx, dir, filesystem.DirectoryOptions{}); err != nil {
					t.Fatal(err)
				}
				want := 2 * (depth - existing)
				if existing > 0 {
					want++
				}
				if got := n.Swap(0); got != int64(want) {
					t.Errorf("requests %d want %d", got, want)
				}
				key := dir + "/文件"
				if err := a.Write(ctx, key, strings.NewReader("first"), filesystem.WriteOptions{}); err != nil {
					t.Fatal(err)
				}
				if got := n.Swap(0); got != 3 {
					t.Errorf("exclusive write requests %d", got)
				}
				if err := a.Write(ctx, key, strings.NewReader("second"), filesystem.WriteOptions{}); !errors.Is(err, filesystem.ErrAlreadyExists) {
					t.Fatal(err)
				}
				if err := a.MakeDirectory(ctx, key, filesystem.DirectoryOptions{}); !errors.Is(err, filesystem.ErrInvalidPath) {
					t.Fatal(err)
				}
				r, err := a.Open(ctx, key)
				if err != nil {
					t.Fatal(err)
				}
				defer r.Close()
				if b, err := io.ReadAll(r); err != nil || string(b) != "first" {
					t.Fatalf("got %q %v", b, err)
				}
			})
		}
	}
}

func TestUnknownParentNeverCreates(t *testing.T) {
	const item = "<response><href>/a/b</href><propstat><prop><resourcetype><collection/></resourcetype></prop><status>HTTP/1.1 200 OK</status></propstat></response>"
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"forbidden", 403, ""},
		{"server error", 500, ""},
		{"empty", 207, ""},
		{"duplicate", 207, item + item},
		{"unrelated", 207, strings.Replace(item, "/a/b", "/a/c", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "PROPFIND" {
					t.Errorf("unexpected %s", r.Method)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, "<multistatus xmlns='DAV:'>", tc.body, "</multistatus>")
			}))
			defer server.Close()
			base, _ := ParseURL(server.URL)
			a := &Adapter{base: base, client: server.Client()}
			if err := a.Write(t.Context(), "a/b/file", strings.NewReader("data"), filesystem.DefaultWriteOptions()); err == nil || errors.Is(err, filesystem.ErrNotFound) {
				t.Fatalf("unconfirmed parent: %v", err)
			}
		})
	}
}

func BenchmarkExistingDirectory(b *testing.B) {
	for _, depth := range []int{1, 16, 128} {
		b.Run(fmt.Sprint(depth), func(b *testing.B) {
			a, n := parentFixture(b, depth)
			dir := strings.TrimPrefix(strings.Repeat("/层", depth), "/")
			for b.Loop() {
				if err := a.MakeDirectory(b.Context(), dir, filesystem.DirectoryOptions{}); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(n.Load())/float64(b.N), "requests/op")
		})
	}
}

func TestDirectoryCheckErrorOnlyBeforeMKCOL(t *testing.T) {
	for _, denied := range []string{"/one/two", "/one", "MKCOL"} {
		t.Run(denied, func(t *testing.T) {
			var creates atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "MKCOL" {
					creates.Add(1)
				}
				if r.Method == "PROPFIND" && r.URL.Path != denied {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusForbidden)
			}))
			defer server.Close()
			base, _ := ParseURL(server.URL)
			a := &Adapter{base: base, client: server.Client()}
			err := a.MakeDirectory(t.Context(), "one/two", filesystem.DirectoryOptions{})
			var check *DirectoryCheckError
			if err == nil || !strings.Contains(err.Error(), "403") || errors.As(err, &check) != (denied != "MKCOL") {
				t.Fatal(err)
			}
			if check != nil {
				if check.Path != strings.TrimPrefix(denied, "/") || creates.Load() != 0 {
					t.Fatal(check.Path, creates.Load())
				}
			} else if creates.Load() != 1 {
				t.Fatal(creates.Load())
			}
		})
	}
}
