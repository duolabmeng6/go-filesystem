package objecttest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
)

func RangeRead(t *testing.T, create func(*testing.T, string, *http.Client) filesystem.Adapter) {
	t.Helper()
	for _, tc := range []struct {
		status         int
		interval, body string
		ok             bool
	}{
		{206, "bytes 2-4/8", "cde", true},
		{200, "", "abcdefgh", true},
		{200, "bytes 2-4/8", "cde", false},
		{206, "bytes 1-3/8", "bcd", false},
		{206, "bytes 2-4/9", "cde", false},
		{206, "bytes 2-4/8", "cd", false},
		{206, "bytes 2-4/8", "cdef", false},
		{206, "", "cde", false},
		{204, "", "", false},
	} {
		t.Run(fmt.Sprintf("range/%d/%s/%d", tc.status, tc.interval, len(tc.body)), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "GET" || r.Header.Get("Range") != "bytes=2-4" {
					t.Errorf("unexpected %s range %q", r.Method, r.Header.Get("Range"))
				}
				if tc.interval != "" {
					w.Header().Set("Content-Range", tc.interval)
				}
				w.WriteHeader(tc.status)
				if tc.body != "" {
					io.WriteString(w, tc.body)
				}
			}))
			defer server.Close()
			tr := &transport{}
			disk := filesystem.NewDisk(create(t, server.URL, &http.Client{Transport: tr}))
			want := filesystem.ByteRange{Start: 2, Length: 3, Size: 8}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := disk.OpenRange(ctx, "file", want); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if _, err := disk.OpenRange(t.Context(), "../file", want); !errors.Is(err, filesystem.ErrInvalidPath) {
				t.Fatal(err)
			}
			for _, invalid := range []filesystem.ByteRange{{}, {Start: -1, Length: 1, Size: 8}, {Start: 7, Length: 2, Size: 8}, {Start: 1, Length: math.MaxInt64, Size: math.MaxInt64}} {
				if _, err := disk.OpenRange(t.Context(), "file", invalid); err == nil {
					t.Fatalf("accepted %+v", invalid)
				}
			}
			got, err := disk.OpenRange(t.Context(), "file", want)
			if tc.ok {
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(got.Body)
				closeErr := got.Body.Close()
				if err != nil || closeErr != nil || string(data) != tc.body || got.Partial != (tc.status == 206) {
					t.Fatalf("read=%q err=%v close=%v partial=%t", data, err, closeErr, got.Partial)
				}
			} else if err == nil || got.Body != nil {
				t.Fatalf("invalid range accepted: %+v %v", got, err)
			}
			if calls.Load() != 1 || tr.closed.Load() != 1 {
				t.Fatalf("requests=%d closes=%d", calls.Load(), tr.closed.Load())
			}
		})
	}
}
