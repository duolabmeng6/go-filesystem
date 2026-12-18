package s3

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPrefetchDirectoriesScopedDisk(t *testing.T) {
	c := newMockClient()
	for i := range 1100 {
		c.objects[fmt.Sprintf("sandbox/root/dir-%04d/test.txt", i)] = mockObject{data: []byte("abc")}
	}
	c.objects["outside/root/private.txt"] = mockObject{}
	d := batchDisk(t, c)
	first, err := d.ListPage(t.Context(), "root")
	if err != nil || first.NextCursor == "" {
		t.Fatalf("expected remote pagination: %v", err)
	}
	pages, err := PrefetchDirectories(t.Context(), d, "root", first, 0)
	if err != nil || len(pages) != 1100 {
		t.Fatalf("indexed %d directories: %v", len(pages), err)
	}
	for dir, page := range pages {
		if !strings.HasPrefix(dir, "root/dir-") || len(page.Items) != 1 || page.Items[0].Path != dir+"/test.txt" || page.Items[0].Size != 3 {
			t.Fatalf("unexpected scope or metadata: %s %v", dir, page)
		}
	}
	if _, err := PrefetchDirectories(t.Context(), d, "root", first, -1); err == nil {
		t.Fatal("accepted negative offset")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := PrefetchDirectories(ctx, d, "root", first, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
