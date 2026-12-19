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

func BenchmarkWebDAVList(b *testing.B) {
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
	b.ReportAllocs()
	for b.Loop() {
		page, err := a.ListPage(b.Context(), "", filesystem.ListOptions{PageSize: 500})
		if err != nil || len(page.Items) != 500 || page.Items[499].Path != "file-00499" || page.NextCursor == "" {
			b.Fatal(err)
		}
	}
}
