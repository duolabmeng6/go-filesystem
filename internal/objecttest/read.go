// Package objecttest checks HTTP response contracts through the actual drivers.
package objecttest

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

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

// FullRead checks complete and empty responses, including a contradictory
// Content-Range header on an otherwise successful status.
func FullRead(t *testing.T, create func(*testing.T, string, *http.Client) filesystem.Adapter) {
	t.Helper()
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
