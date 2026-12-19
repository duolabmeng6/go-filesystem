package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	fs "github.com/duolabmeng6/go-filesystem"
)

type bodySink struct{ Client }

func (bodySink) PutObject(_ context.Context, in *awss3.PutObjectInput, _ ...func(*awss3.Options)) (*awss3.PutObjectOutput, error) {
	n, err := io.Copy(io.Discard, in.Body)
	if err == nil && (in.ContentLength == nil || *in.ContentLength != n) {
		return nil, errors.New("incorrect body length")
	}
	return &awss3.PutObjectOutput{}, err
}

func BenchmarkStreamWrite(b *testing.B) {
	a := &Adapter{client: bodySink{}}
	for _, kind := range []string{"buffer", "unknown", "large"} {
		b.Run(kind, func(b *testing.B) {
			data := bytes.Repeat([]byte("x"), 256)
			if kind == "large" {
				data = bytes.Repeat(data, 4096)
			}
			for b.Loop() {
				var reader io.Reader = bytes.NewBuffer(data)
				if kind != "buffer" {
					reader = struct{ io.Reader }{reader}
				}
				if err := a.Write(b.Context(), "file", reader, fs.DefaultWriteOptions()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

type cancelBody struct {
	cancel context.CancelFunc
	calls  int
}

func (r *cancelBody) Read(p []byte) (int, error) {
	r.calls++
	r.cancel()
	if r.calls > 1 {
		return 0, io.EOF
	}
	return copy(p, "data"), nil
}

func TestWriteStopsReadingCanceledStream(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &cancelBody{cancel: cancel}
	m := newMockClient()
	a := &Adapter{client: m}
	if err := a.Write(ctx, "file", r, fs.DefaultWriteOptions()); !errors.Is(err, context.Canceled) || r.calls != 1 || m.lastPut != nil {
		t.Fatalf("reads=%d err=%v", r.calls, err)
	}
}

func TestWriteSmallStreamsWithoutTempDirectory(t *testing.T) {
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, t.TempDir()+"/absent")
	}
	for _, n := range []int{0, 1, 256, 8191, 8192, 65537} {
		content := strings.Repeat("x", n)
		for _, unknown := range []bool{false, true} {
			buf := bytes.NewBufferString("skip" + content)
			buf.Next(4)
			var r io.Reader = buf
			if unknown {
				if n > 8192 {
					continue
				}
				r = struct{ io.Reader }{buf}
			}
			m := newMockClient()
			a := &Adapter{client: m}
			if err := a.Write(t.Context(), "file", r, fs.DefaultWriteOptions()); err != nil || buf.Len() != 0 || string(m.objects["file"].data) != content {
				t.Fatalf("length=%d unknown=%t err=%v", n, unknown, err)
			}
		}
	}
}
