package uploadbody

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"
)

func TestSpoolBoundary(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, dir)
	}
	for _, n := range []int{0, 1, memoryLimit - 1, memoryLimit, memoryLimit + 1, 32768, 65537} {
		src := make([]byte, n)
		for i := range src {
			src[i] = byte(i * 71)
		}
		for _, wrap := range []func(io.Reader) io.Reader{iotest.OneByteReader, iotest.HalfReader, iotest.DataErrReader} {
			body, size, cleanup, err := Spool(t.Context(), wrap(bytes.NewReader(src)), "test-*")
			if err != nil {
				t.Fatal(err)
			}
			_, file := body.(*os.File)
			if file != (n > memoryLimit) || int64(n) != size {
				t.Errorf("n=%d file=%t size=%d", n, file, size)
			}
			for range 2 {
				if _, err := body.Seek(0, io.SeekStart); err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(body)
				if err != nil || !bytes.Equal(data, src) {
					t.Fatalf("n=%d read=%d err=%v", n, len(data), err)
				}
			}
			cleanup()
		}
		for _, cancelAtEnd := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			want := io.ErrUnexpectedEOF
			if cancelAtEnd {
				want = context.Canceled
			}
			reader := io.MultiReader(bytes.NewReader(src), endReader(func() error {
				if cancelAtEnd {
					cancel()
					return io.EOF
				}
				return want
			}))
			body, _, cleanup, err := Spool(ctx, reader, "test-*")
			cancel()
			if !errors.Is(err, want) || body != nil || cleanup != nil {
				t.Fatalf("n=%d want=%v err=%v", n, want, err)
			}
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatalf("n=%d files=%v err=%v", n, files, err)
		}
	}
}

type endReader func() error

func (f endReader) Read([]byte) (int, error) { return 0, f() }

type staged struct {
	io.Reader
	take func() ([]byte, error)
}

func (s staged) TakeUploadBytes() ([]byte, error) { return s.take() }

func TestStagedReplay(t *testing.T) {
	for _, n := range []int{0, memoryLimit, memoryLimit + 1, 256 << 10} {
		data := bytes.Repeat([]byte{'x'}, n)
		for _, enabled := range []bool{true, false} {
			src := staged{bytes.NewReader(data), func() ([]byte, error) {
				if enabled {
					return data, nil
				}
				return nil, nil
			}}
			body, size, cleanup, err := Spool(t.Context(), src, "staged-*")
			if err != nil {
				t.Fatal(err)
			}
			_, file := body.(*os.File)
			if file != (!enabled && n > memoryLimit) || size != int64(n) {
				t.Errorf("enabled=%t len=%d file=%t size=%d", enabled, n, file, size)
			}
			for range 2 {
				if _, err := body.Seek(0, io.SeekStart); err != nil {
					t.Fatal(err)
				}
				if got, err := io.ReadAll(body); err != nil || !bytes.Equal(data, got) {
					t.Errorf("read %d: %v", len(got), err)
				}
			}
			cleanup()
		}
	}
	for _, want := range []error{io.ErrUnexpectedEOF, context.Canceled} {
		ctx, cancel := context.WithCancel(t.Context())
		src := staged{nil, func() ([]byte, error) {
			if want == context.Canceled {
				cancel()
				return []byte("aborted"), nil
			}
			return nil, want
		}}
		body, _, cleanup, err := Spool(ctx, src, "staged-*")
		cancel()
		if !errors.Is(err, want) || body != nil || cleanup != nil {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
}

type borrowedSection struct {
	io.Reader
	take func() (*io.SectionReader, error)
}

func (b borrowedSection) TakeUploadSection() (*io.SectionReader, error) { return b.take() }

func TestBorrowedSection(t *testing.T) {
	for _, size := range []int{0, 1, memoryLimit + 1, 1 << 20} {
		payload := bytes.Repeat([]byte("x"), size)
		backing := bytes.NewReader(append(append([]byte("prefix"), payload...), "suffix"...))
		section := io.NewSectionReader(backing, 6, int64(size))
		_, _ = section.Seek(0, io.SeekEnd)
		r := borrowedSection{nil, func() (*io.SectionReader, error) { return section, nil }}
		body, n, cleanup, err := Spool(t.Context(), r, "test-*")
		if err != nil || n != int64(size) || body != section {
			t.Fatalf("size=%d length=%d err=%v", size, n, err)
		}
		for range 2 {
			got, err := io.ReadAll(body)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("size=%d read=%d err=%v", size, len(got), err)
			}
			if _, err := body.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
		}
		cleanup()
	}
	for _, mode := range []string{"before", "during", "error", "fallback"} {
		ctx, cancel := context.WithCancel(t.Context())
		if mode == "before" {
			cancel()
		}
		r := borrowedSection{bytes.NewReader([]byte("ok")), func() (*io.SectionReader, error) {
			switch mode {
			case "before":
				t.Fatal("called after cancellation")
			case "during":
				cancel()
			case "error":
				return nil, io.ErrUnexpectedEOF
			}
			return nil, nil
		}}
		body, n, cleanup, err := Spool(ctx, r, "test-*")
		cancel()
		if mode == "fallback" {
			if err != nil || n != 2 {
				t.Fatal(n, err)
			}
			cleanup()
			continue
		}
		want := context.Canceled
		if mode == "error" {
			want = io.ErrUnexpectedEOF
		}
		if !errors.Is(err, want) || body != nil || cleanup != nil {
			t.Fatal(mode, err)
		}
	}
}
