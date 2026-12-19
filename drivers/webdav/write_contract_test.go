package webdav

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
)

func TestBufferedWritesNeedNoSpool(t *testing.T) {
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, t.TempDir()+"/absent")
	}
	for _, content := range []string{"", "文档", strings.Repeat("x", 65537)} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil || len(r.TransferEncoding) != 0 || r.ContentLength != int64(len(content)) || string(data) != content {
				t.Errorf("length=%d body=%d err=%v", r.ContentLength, len(data), err)
			}
			w.WriteHeader(http.StatusCreated)
		}))
		base, err := ParseURL(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		a := &Adapter{base: base, client: server.Client()}
		for _, reader := range []io.Reader{bytes.NewReader([]byte("x" + content)), bytes.NewBufferString("x" + content), strings.NewReader("x" + content)} {
			if _, err := io.ReadFull(reader, make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			if err := a.Write(t.Context(), "file", reader, filesystem.DefaultWriteOptions()); err != nil {
				t.Fatal(err)
			}
		}
		server.Close()
	}
}

func TestCollectionRejectionIsSpecificAndSafe(t *testing.T) {
	for _, method := range []string{"MKCOL", "PUT"} {
		for _, message := range []string{"sandbox name is too long", "other private text", "sandbox name is too long extra"} {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(400)
				fmt.Fprintf(w, `<d:error xmlns:d="DAV:" xmlns:s="urn:example"><s:message>%s</s:message></d:error>`, message)
			}))
			base, err := ParseURL(s.URL)
			if err != nil {
				t.Fatal(err)
			}
			a := &Adapter{base: base, client: s.Client()}
			_, err = a.request(t.Context(), method, "private", nil, nil)
			s.Close()
			want := method == "MKCOL" && message == "sandbox name is too long"
			if err == nil || errors.Is(err, ErrCollectionNameTooLong) != want || strings.Contains(err.Error(), "private") {
				t.Fatalf("%s: %v", method, err)
			}
		}
	}
}

func TestStreamWritesUseExactLength(t *testing.T) {
	for _, n := range []int{0, 1, 8191, 8192, 8193, 65537} {
		content := strings.Repeat("z", n)
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil || r.ContentLength != int64(n) || len(r.TransferEncoding) != 0 || string(data) != content {
				t.Errorf("n=%d size=%d data=%d err=%v", n, r.ContentLength, len(data), err)
			}
			w.WriteHeader(201)
		}))
		base, err := ParseURL(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		a := &Adapter{base: base, client: s.Client()}
		err = a.Write(t.Context(), "file", struct{ io.Reader }{strings.NewReader(content)}, filesystem.DefaultWriteOptions())
		s.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}
