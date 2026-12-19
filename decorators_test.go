package filesystem

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestScopedAdapterAppliesPrefixAndStripsList(t *testing.T) {
	base := newMemoryAdapter()
	scoped, err := Scoped(base, "tenant/a")
	if err != nil {
		t.Fatalf("scoped: %v", err)
	}
	disk := NewDisk(scoped)
	if err := disk.Put(context.Background(), "file.txt", []byte("x")); err != nil {
		t.Fatalf("put: %v", err)
	}
	exists, err := base.Exists(context.Background(), "tenant/a/file.txt")
	if err != nil || !exists {
		t.Fatalf("base exists=%v err=%v", exists, err)
	}
}

func TestReadOnlyBlocksWritesButKeepsReads(t *testing.T) {
	base := newMemoryAdapter()
	if err := base.Write(context.Background(), "file.txt", strings.NewReader("x"), DefaultWriteOptions()); err != nil {
		t.Fatalf("base write: %v", err)
	}
	disk := NewDisk(ReadOnly(base))
	if _, err := disk.Get(context.Background(), "file.txt"); err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := disk.Put(context.Background(), "file.txt", []byte("y")); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected read only, got %v", err)
	}
}

type rangeRecorder struct {
	Adapter
	key string
}

func (a *rangeRecorder) OpenRange(_ context.Context, key string, _ ByteRange) (RangeResponse, error) {
	a.key = key
	return RangeResponse{}, ErrNotFound
}

type opaqueRangeWrapper struct{ Adapter }

func (w opaqueRangeWrapper) Unwrap() Adapter { return w.Adapter }

func TestRangeScopeAndWrapperBoundaries(t *testing.T) {
	base := &rangeRecorder{Adapter: newMemoryAdapter()}
	first, err := Scoped(base, "tenant")
	if err != nil {
		t.Fatal(err)
	}
	second, err := Scoped(ReadOnly(first), "docs")
	if err != nil {
		t.Fatal(err)
	}
	r := ByteRange{Start: 0, Length: 1, Size: 1}
	for _, adapter := range []Adapter{second, ReadOnly(second)} {
		disk := NewDisk(adapter)
		base.key = ""
		if !disk.SupportsRange() {
			t.Fatal("range unavailable")
		}
		if _, err := disk.OpenRange(t.Context(), "../escape", r); !errors.Is(err, ErrInvalidPath) || base.key != "" {
			t.Fatalf("escape %q %v", base.key, err)
		}
		if _, err := disk.OpenRange(t.Context(), "a.txt", r); !errors.Is(err, ErrNotFound) || base.key != "tenant/docs/a.txt" {
			t.Fatalf("scope %q %v", base.key, err)
		}
		if err := disk.Put(t.Context(), "a.txt", nil); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("read-only: %v", err)
		}
	}
	base.key = ""
	for _, adapter := range []Adapter{opaqueRangeWrapper{base}, ReadOnly(opaqueRangeWrapper{base}), newMemoryAdapter()} {
		disk := NewDisk(adapter)
		if disk.SupportsRange() {
			t.Fatal("must not bypass wrapper")
		}
		if _, err := disk.OpenRange(t.Context(), "file", r); !errors.Is(err, ErrUnsupported) || base.key != "" {
			t.Fatalf("unsupported %q %v", base.key, err)
		}
	}
}
