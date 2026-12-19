package objectlist_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/drivers/oss"
	"github.com/duolabmeng6/go-filesystem/drivers/s3"
)

func TestScopedTailUsesIndependentStart(t *testing.T) {
	for _, driver := range []string{"s3", "oss"} {
		for _, status := range []int{200, 400, 403, 501} {
			t.Run(fmt.Sprintf("%s/%d", driver, status), func(t *testing.T) {
				var calls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					q := r.URL.Query()
					if q.Get("prefix") != "tenant/root/" || q.Get("start-after") != "tenant/root/a" || q.Has("continuation-token") || q.Has("delimiter") {
						t.Error("unexpected prefix, start or cursor")
					}
					w.Header().Set("Content-Type", "application/xml")
					if status != 200 {
						w.WriteHeader(status)
						fmt.Fprint(w, "<Error><Code>InvalidArgument</Code><Message>unsupported</Message></Error>")
						return
					}
					fmt.Fprint(w, "<ListBucketResult><IsTruncated>false</IsTruncated>")
					for i := range 16 {
						fmt.Fprintf(w, "<Contents><Key>tenant/root/%s/file</Key><Size>3</Size></Contents>", tailDir(i))
					}
					fmt.Fprint(w, "</ListBucketResult>")
				}))
				defer server.Close()
				var disk *filesystem.Disk
				var err error
				var fetch func(context.Context, *filesystem.Disk, string, string, filesystem.Page, int) (map[string]filesystem.Page, bool, error)
				if driver == "s3" {
					disk, err = s3.NewDisk(t.Context(), s3.Config{Bucket: "bucket", Region: "us-east-1", Endpoint: server.URL, UsePathStyle: true, DisableSSL: true, PathPrefix: "tenant", AccessKeyID: "test", AccessKeySecret: "test"})
					fetch = s3.PrefetchDirectoryPage
				} else {
					disk, err = oss.NewDisk(oss.Config{Bucket: "bucket", Region: "cn-hangzhou", Endpoint: server.URL, UsePathStyle: true, DisableSSL: true, PathPrefix: "tenant"})
					fetch = oss.PrefetchDirectoryPage
				}
				if err != nil {
					t.Fatal(err)
				}
				page := filesystem.Page{Items: []filesystem.Entry{{Path: "root/0", Type: filesystem.EntryDirectory}}}
				for i := range 16 {
					page.Items = append(page.Items, filesystem.Entry{Path: "root/" + tailDir(i), Type: filesystem.EntryDirectory})
				}
				pages, attempted, err := fetch(t.Context(), disk, "root", "delimiter", page, 1)
				if !attempted || err != nil || calls.Load() != 1 {
					t.Fatalf("calls=%d attempted=%v err=%v", calls.Load(), attempted, err)
				}
				if status != 200 {
					if pages != nil {
						t.Fatal("indexed a rejected listing")
					}
					return
				}
				if len(pages) != 16 {
					t.Fatalf("indexed %d", len(pages))
				}
				for dir, p := range pages {
					if !strings.HasPrefix(dir, "root/") || len(p.Items) != 1 || p.Items[0].Path != dir+"/file" || p.Items[0].Size != 3 {
						t.Fatalf("bad child %q", dir)
					}
				}
			})
		}
	}
}

func tailDir(i int) string {
	if i == 0 {
		return "a"
	}
	if i == 1 {
		return "a.b"
	}
	return fmt.Sprintf("dir-%02d", i)
}
