package s3

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"github.com/duolabmeng6/go-filesystem"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFullSHA256(t *testing.T) {
	sum := sha256.Sum256([]byte("abc"))
	encoded := base64.StdEncoding.EncodeToString(sum[:])
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" {
			t.Errorf("unexpected request %s", r.Method)
		}
		h := w.Header()
		h.Set("Content-Length", "3")
		h.Set("X-Amz-Checksum-Sha256", encoded)
		h.Set("X-Amz-Checksum-Type", "FULL_OBJECT")
		switch r.URL.Path {
		case "/bucket/prefix/ok":
		case "/bucket/prefix/unknown":
			h.Del("X-Amz-Checksum-Type")
		case "/bucket/prefix/composite":
			h.Set("X-Amz-Checksum-Type", "COMPOSITE")
		case "/bucket/prefix/missing":
			h.Del("X-Amz-Checksum-Sha256")
		case "/bucket/prefix/short":
			h.Set("X-Amz-Checksum-Sha256", "YWJj")
		case "/bucket/prefix/malformed":
			h.Set("X-Amz-Checksum-Sha256", encoded+"-2")
		case "/bucket/prefix/duplicate":
			h.Add("X-Amz-Checksum-Sha256", encoded)
		case "/bucket/prefix/encoded":
			h.Set("Content-Encoding", "gzip")
		case "/bucket/prefix/archived":
			h.Set("X-Amz-Storage-Class", "GLACIER")
		case "/bucket/prefix/partial":
			w.WriteHeader(206)
		case "/bucket/prefix/denied":
			w.WriteHeader(403)
		default:
			t.Errorf("unexpected key %s", r.URL.Path)
		}
	}))
	defer server.Close()
	d, err := NewDisk(t.Context(), Config{Bucket: "bucket", PathPrefix: "prefix", Region: "us-east-1", Endpoint: server.URL, UsePathStyle: true, AccessKeyID: "fixture", AccessKeySecret: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	d = filesystem.NewDisk(filesystem.ReadOnly(d.Adapter()))
	got, n, err := d.FullSHA256(t.Context(), "ok")
	if err != nil || got != sum || n != 3 {
		t.Fatal(got, n, err)
	}
	for _, name := range []string{"unknown", "composite", "missing", "short", "malformed", "duplicate", "encoded", "archived", "partial", "denied", "../outside", ""} {
		if got, n, err := d.FullSHA256(t.Context(), name); err == nil || got != [32]byte{} || n != 0 {
			t.Errorf("%s: %v %d %v", name, got, n, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := d.FullSHA256(ctx, "ok"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
