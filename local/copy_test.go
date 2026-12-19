package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
)

func BenchmarkCopySmall(b *testing.B) {
	var reader bytes.Reader
	data := []byte("part-000.txt")
	for b.Loop() {
		reader.Reset(data)
		if n, err := copyWithContext(b.Context(), io.Discard, &reader); err != nil || n != int64(len(data)) {
			b.Fatal(n, err)
		}
	}
}

type bufferProbe struct {
	cancel context.CancelFunc
}

func (p bufferProbe) Read(buf []byte) (int, error) {
	if !bytes.Equal(buf, make([]byte, len(buf))) {
		return 0, errors.New("buffer retained another file's data")
	}
	for i := range buf {
		buf[i] = 0xff
	}
	if p.cancel != nil {
		p.cancel()
	}
	return 1, io.EOF
}

func TestCopyBufferIsolation(t *testing.T) {
	for _, stop := range []bool{true, false, false, true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		probe := bufferProbe{}
		if stop {
			probe.cancel = cancel
		}
		var out bytes.Buffer
		n, err := copyWithContext(ctx, &out, probe)
		cancel()
		if stop {
			if n != 0 || out.Len() != 0 || !errors.Is(err, context.Canceled) {
				t.Fatal(n, out.Len(), err)
			}
		} else if err != nil || n != 1 || !bytes.Equal(out.Bytes(), []byte{0xff}) {
			t.Fatal(n, out.Len(), err)
		}
	}
}

func TestCopyConcurrentBoundaries(t *testing.T) {
	for i, size := range []int{0, 1, 32767, 32768, 32769, 65536, 65537} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			data := bytes.Repeat([]byte{byte(i + 1)}, size)
			var out bytes.Buffer
			n, err := copyWithContext(t.Context(), &out, bytes.NewReader(data))
			if err != nil || n != int64(size) || !bytes.Equal(out.Bytes(), data) {
				t.Fatal(n, out.Len(), err)
			}
		})
	}
}
