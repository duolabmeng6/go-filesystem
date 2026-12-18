package filesystem_test

import (
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	fs "github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/drivers/oss"
	"github.com/duolabmeng6/go-filesystem/drivers/s3"
)

func TestCloudPartManifest(t *testing.T) {
	for _, driver := range []string{"oss", "s3"} {
		t.Run(driver, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != "POST" {
					http.Error(w, "unexpected request", 400)
					return
				}
				var body struct {
					Parts []fs.MultipartUploadPart `xml:"Part"`
				}
				if err := xml.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if r.URL.Query().Get("uploadId") == "valid" && !slices.Equal(body.Parts, []fs.MultipartUploadPart{{PartNumber: 1, ETag: "a"}, {PartNumber: 3, ETag: "b"}, {PartNumber: 10000, ETag: "c"}}) {
					t.Errorf("wire manifest: %v", body.Parts)
				}
				w.Header().Set("Content-Type", "application/xml")
				fmt.Fprint(w, "<CompleteMultipartUploadResult><ETag>done</ETag></CompleteMultipartUploadResult>")
			}))
			defer server.Close()
			var a fs.MultipartUploader
			var err error
			if driver == "oss" {
				a, err = oss.New(oss.Config{Bucket: "test", Region: "cn-hangzhou", Endpoint: server.URL, UsePathStyle: true, AccessKeyID: "test", AccessKeySecret: "test"})
			} else {
				a, err = s3.New(t.Context(), s3.Config{Bucket: "test", Region: "us-east-1", Endpoint: server.URL, UsePathStyle: true, AccessKeyID: "test", AccessKeySecret: "test"})
			}
			if err != nil {
				t.Fatal(err)
			}
			opts := fs.WriteOptions{Overwrite: true}
			original := []fs.MultipartUploadPart{{PartNumber: 1, ETag: "a"}, {PartNumber: 3, ETag: "b"}, {PartNumber: 10000, ETag: "c"}}
			for i := range original {
				for j := range original {
					if i == j {
						continue
					}
					parts := []fs.MultipartUploadPart{original[i], original[j], original[3-i-j]}
					before := slices.Clone(parts)
					if err := a.CompleteMultipartUpload(t.Context(), "key", "valid", parts, opts); err != nil || !slices.Equal(parts, before) {
						t.Errorf("input %v became %v: %v", before, parts, err)
					}
				}
			}
			if requests.Load() != 6 {
				t.Fatalf("valid requests: %d", requests.Load())
			}
			invalid := []int{-1, 0, 10001}
			if strconv.IntSize == 64 {
				n := int64(1) << 32
				invalid = append(invalid, int(n+1))
			}
			for _, n := range invalid {
				requests.Store(0)
				_, err := a.UploadPart(t.Context(), "key", "invalid", n, strings.NewReader("x"), 1)
				if !errors.Is(err, fs.ErrInvalidPath) || requests.Load() != 0 {
					t.Errorf("upload %d: requests=%d err=%v", n, requests.Load(), err)
				}
			}
			for _, n := range append(invalid, 1, 2) {
				for _, tag := range []string{"x", " ", ""} {
					if n == 2 && tag == "x" {
						continue
					}
					parts := []fs.MultipartUploadPart{{PartNumber: n, ETag: tag}, original[0]}
					before := slices.Clone(parts)
					requests.Store(0)
					err := a.CompleteMultipartUpload(t.Context(), "key", "invalid", parts, opts)
					if !errors.Is(err, fs.ErrInvalidPath) || requests.Load() != 0 || !slices.Equal(parts, before) {
						t.Errorf("complete %v: requests=%d err=%v", before, requests.Load(), err)
					}
				}
			}
		})
	}
}
