package s3

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/objecttest"
)

func TestOpenSDKRejectsIncompleteResponses(t *testing.T) {
	objecttest.DownloadResponses(t, "text/markdown", func(t *testing.T, endpoint string, client *http.Client) filesystem.Adapter {
		sdk := awss3.NewFromConfig(aws.Config{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: client}, func(o *awss3.Options) {
			o.BaseEndpoint = aws.String(endpoint)
			o.UsePathStyle = true
			applyS3CompatibilityOptions(o)
		})
		return &Adapter{client: sdk, bucket: "test"}
	})
}

type openResponseClient struct {
	*mockClient
	output *awss3.GetObjectOutput
	err    error
}

func (c *openResponseClient) GetObject(context.Context, *awss3.GetObjectInput, ...func(*awss3.Options)) (*awss3.GetObjectOutput, error) {
	return c.output, c.err
}

func TestOpenClosesBodyOnClientError(t *testing.T) {
	var closed atomic.Int32
	body := &objecttest.Body{ReadCloser: io.NopCloser(strings.NewReader("partial")), Closed: &closed}
	want := errors.New("upstream")
	a := &Adapter{client: &openResponseClient{output: &awss3.GetObjectOutput{Body: body}, err: want}}
	result, err := a.Open(context.Background(), "file")
	if result != nil || !errors.Is(err, want) || closed.Load() != 1 {
		t.Fatalf("body %v, error %v, closes %d", result, err, closed.Load())
	}
}

func TestOpenRejectsMissingBody(t *testing.T) {
	for _, length := range []*int64{nil, aws.Int64(0), aws.Int64(42)} {
		a := &Adapter{client: &openResponseClient{output: &awss3.GetObjectOutput{ContentLength: length}}}
		body, err := a.Open(context.Background(), "file")
		if err == nil || body != nil {
			t.Fatalf("length %v: expected error, got body %v, err %v", length, body, err)
		}
	}
}
