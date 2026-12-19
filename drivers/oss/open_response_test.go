package oss

import (
	"context"
	"errors"
	"io"
	"net/http"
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
