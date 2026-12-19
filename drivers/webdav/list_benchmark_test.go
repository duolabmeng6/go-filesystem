package webdav

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
)

type listResponse string

func (r listResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 207, Body: io.NopCloser(strings.NewReader(string(r))), Header: http.Header{"Content-Type": {"application/xml"}}, Request: req}, nil
}

func wideAdapter(b *testing.B) filesystem.Adapter {
	var body strings.Builder
	body.WriteString(`<multistatus xmlns="DAV:">`)
	for i := range 10000 {
		fmt.Fprintf(&body, `<response><href>/dav/file-%05d</href><propstat><status>HTTP/1.1 200 OK</status><prop><resourcetype/><getcontentlength>11</getcontentlength><getlastmodified>Wed, 21 Oct 2015 07:28:00 GMT</getlastmodified></prop></propstat></response>`, i*7919%10000)
	}
	body.WriteString("</multistatus>")
	a, err := NewFactoryWithTransport(listResponse(body.String()))(b.Context(), filesystem.DiskConfig{Options: map[string]any{"url": "http://example.test/dav/"}})
	if err != nil {
		b.Fatal(err)
	}
	return a
}

func BenchmarkWebDAVList(b *testing.B) {
	a := wideAdapter(b)
	b.ReportAllocs()
	for b.Loop() {
		page, err := a.ListPage(b.Context(), "", filesystem.ListOptions{PageSize: 500})
		if err != nil || len(page.Items) != 500 || page.Items[499].Path != "file-00499" || page.NextCursor == "" {
			b.Fatal(err)
		}
	}
}

func BenchmarkWebDAVScan(b *testing.B) {
	disk := filesystem.NewDisk(filesystem.ReadOnly(wideAdapter(b)))
	for _, mode := range []string{"paged", "scan"} {
		b.Run(mode, func(b *testing.B) {
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				var it filesystem.EntryIterator
				var err error
				if mode == "scan" {
					it, err = disk.ScanTree(ctx, "")
				} else {
					it, err = disk.List(ctx, "", filesystem.WithRecursive(true))
				}
				if err != nil {
					b.Fatal(err)
				}
				for i := range 10000 {
					v, err := it.Next(ctx)
					if err != nil || v.Path != fmt.Sprintf("file-%05d", i) || v.Size != 11 {
						b.Fatal(i, v, err)
					}
				}
				if _, err := it.Next(ctx); err != io.EOF {
					b.Fatal(err)
				}
				if err := it.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
