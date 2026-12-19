package oss

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	aliyunoss "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/objecttest"
)

func TestOpenSDKRejectsIncompleteResponses(t *testing.T) {
	objecttest.DownloadResponses(t, "text/markdown", func(t *testing.T, endpoint string, client *http.Client) filesystem.Adapter {
		a, err := New(Config{Bucket: "test", Region: "cn-hangzhou", Endpoint: endpoint, UsePathStyle: true, AccessKeyID: "test", AccessKeySecret: "test", HTTPClient: client})
		if err != nil {
			t.Fatal(err)
		}
		return a
	})
}

type openResponseClient struct {
	*mockClient
	output *aliyunoss.GetObjectResult
	err    error
}

func (c *openResponseClient) GetObject(context.Context, *aliyunoss.GetObjectRequest, ...func(*aliyunoss.Options)) (*aliyunoss.GetObjectResult, error) {
	return c.output, c.err
}
func TestOpenClosesBodyOnClientError(t *testing.T) {
	var closed atomic.Int32
	body := &objecttest.Body{ReadCloser: io.NopCloser(strings.NewReader("partial")), Closed: &closed}
	want := errors.New("upstream")
	a := &Adapter{client: &openResponseClient{output: &aliyunoss.GetObjectResult{Body: body}, err: want}}
	result, err := a.Open(context.Background(), "file")
	if result != nil || !errors.Is(err, want) || closed.Load() != 1 {
		t.Fatalf("body %v, error %v, closes %d", result, err, closed.Load())
	}
}

func TestOpenRejectsMissingBody(t *testing.T) {
	for _, length := range []int64{0, 42} {
		a := &Adapter{client: &openResponseClient{output: &aliyunoss.GetObjectResult{ContentLength: length}}}
		body, err := a.Open(context.Background(), "file")
		if err == nil || body != nil {
			t.Fatalf("length %d: expected error, got body %v, err %v", length, body, err)
		}
	}
}

func TestOpenWithInfoPreservesLengthWhenServerNegotiatesGzip(t *testing.T) {
	const content = "a text response that can be compressed"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			zipped := gzip.NewWriter(w)
			_, _ = io.WriteString(zipped, content)
			_ = zipped.Close()
			return
		}
		_, _ = io.WriteString(w, content)
	}))
	defer server.Close()
	a, err := New(Config{Bucket: "test", Region: "cn-hangzhou", Endpoint: server.URL, UsePathStyle: true, AccessKeyID: "test", AccessKeySecret: "test", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	result, info, err := a.OpenWithInfo(t.Context(), "file.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer result.Body.Close()
	body, err := io.ReadAll(result.Body)
	if err != nil || string(body) != content || info.Size != int64(len(body)) {
		t.Fatalf("bytes=%d metadata=%d err=%v", len(body), info.Size, err)
	}
}
