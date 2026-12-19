// Package objecttest checks HTTP response contracts through the actual drivers.
package objecttest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/duolabmeng6/go-filesystem"
)

type transport struct{ closed atomic.Int32 }

type Body struct {
	io.ReadCloser
	Closed *atomic.Int32
}

func (b *Body) Close() error { b.Closed.Add(1); return b.ReadCloser.Close() }
func (tr *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		res.Body = &Body{res.Body, &tr.closed}
	}
	return res, err
}

// DownloadResponses checks complete and empty responses, including a contradictory
// Content-Range header on an otherwise successful status.
func DownloadResponses(t *testing.T, wantType string, create func(*testing.T, string, *http.Client) filesystem.Adapter) {
	t.Helper()
	RangeRead(t, create)
	t.Run("stream metadata", func(t *testing.T) {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if r.Method != "GET" || r.URL.Path == "" {
				t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "text/markdown")
			io.WriteString(w, "# document")
		}))
		defer server.Close()
		tr := &transport{}
		adapter := create(t, server.URL, &http.Client{Transport: tr})
		disk := filesystem.NewDisk(adapter)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, _, err := disk.OpenWithContentType(ctx, "file"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		for _, invalid := range []string{"", "../file", "/file"} {
			if _, _, err := disk.OpenWithContentType(t.Context(), invalid); !errors.Is(err, filesystem.ErrInvalidPath) {
				t.Fatalf("invalid %q: %v", invalid, err)
			}
		}
		body, mime, err := disk.OpenWithContentType(t.Context(), "file")
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(body)
		closeErr := body.Close()
		if err != nil || closeErr != nil || string(data) != "# document" || tr.closed.Load() != 1 || requests.Load() != 1 {
			t.Fatalf("data=%q err=%v close=%v closes=%d requests=%d", data, err, closeErr, tr.closed.Load(), requests.Load())
		}
		if mime != wantType {
			t.Fatalf("type=%q want %q", mime, wantType)
		}
	})
	if wantType != "" {
		t.Run("same response metadata", func(t *testing.T) {
			var calls atomic.Int32
			stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if strings.HasSuffix(r.URL.Path, "/chunked") {
					w.(http.Flusher).Flush()
					io.WriteString(w, "body")
					return
				}
				if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/base/docs/file") || r.Header.Get("Range") != "" {
					t.Errorf("unexpected %s %q", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", wantType)
				w.Header().Set("Last-Modified", stamp.Format(http.TimeFormat))
				io.WriteString(w, "# document")
			}))
			defer server.Close()
			tr := &transport{}
			adapter, err := filesystem.Scoped(create(t, server.URL, &http.Client{Transport: tr}), "base")
			if err != nil {
				t.Fatal(err)
			}
			adapter, err = filesystem.Scoped(filesystem.ReadOnly(adapter), "docs")
			if err != nil {
				t.Fatal(err)
			}
			disk := filesystem.NewDisk(adapter)
			if !disk.SupportsOpenWithInfo() {
				t.Fatal("missing metadata support")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, _, err := disk.OpenWithInfo(ctx, "file"); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if _, _, err := disk.OpenWithInfo(t.Context(), "../file"); !errors.Is(err, filesystem.ErrInvalidPath) {
				t.Fatal(err)
			}
			stream, info, err := disk.OpenWithInfo(t.Context(), "file")
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(stream.Body)
			closeErr := stream.Body.Close()
			if err != nil || closeErr != nil || string(data) != "# document" || stream.Partial || stream.ContentType != wantType || info.IsDir || info.Path != "file" || info.Size != int64(len(data)) || !info.LastModified.Equal(stamp) || calls.Load() != 1 || tr.closed.Load() != 1 {
				t.Fatalf("metadata=%+v stream=%+v bytes=%q err=%v close=%v calls=%d closes=%d", info, stream, data, err, closeErr, calls.Load(), tr.closed.Load())
			}
			stream, info, err = disk.OpenWithInfo(t.Context(), "chunked")
			if err != nil {
				t.Fatal(err)
			}
			data, err = io.ReadAll(stream.Body)
			closeErr = stream.Body.Close()
			if err != nil || closeErr != nil || string(data) != "body" || info.Size != -1 {
				t.Fatalf("chunked size=%d bytes=%q err=%v close=%v", info.Size, data, err, closeErr)
			}
		})
	}
	for status := 200; status < 300; status++ {
		for _, partial := range []bool{false, true} {
			for _, payload := range []string{"", "contents"} {
				t.Run(fmt.Sprintf("%d/range=%t/len=%d", status, partial, len(payload)), func(t *testing.T) {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method != "GET" || r.Header.Get("Range") != "" {
							t.Errorf("unexpected %s Range=%q", r.Method, r.Header.Get("Range"))
						}
						if partial {
							w.Header().Set("Content-Range", "bytes 0-7/16")
						}
						w.WriteHeader(status)
						if status != 204 {
							_, _ = io.WriteString(w, payload)
						}
					}))
					defer server.Close()
					tr := &transport{}
					adapter := create(t, server.URL, &http.Client{Transport: tr})
					body, err := adapter.Open(t.Context(), "file")
					if partial || (status != 200 && status != 203) {
						if err == nil || body != nil {
							t.Fatalf("unexpected full read: %v %v", body, err)
						}
					} else {
						if err != nil || body == nil {
							t.Fatalf("missing body: %v", err)
						}
						data, err := io.ReadAll(body)
						closeErr := body.Close()
						if err != nil || closeErr != nil || string(data) != payload {
							t.Fatalf("body=%q err=%v close=%v", data, err, closeErr)
						}
					}
					if tr.closed.Load() != 1 {
						t.Fatalf("response closed %d times", tr.closed.Load())
					}
				})
			}
		}
	}
}
