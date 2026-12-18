package oss

import (
	"fmt"
	"testing"

	"github.com/duolabmeng6/go-filesystem"
)

func TestPrefetchScopedDirectoryThresholds(t *testing.T) {
	for _, count := range []int{15, 16, 999, 1000, 1001, 4000, 4001} {
		c := newMockClient()
		c.objects["outside/private"] = mockObject{}
		for i := range count {
			c.objects[fmt.Sprintf("scope/root/dir-%04d/文档", i)] = mockObject{data: []byte("abc")}
		}
		disk, err := NewDisk(Config{Bucket: "bucket", Region: "cn-hangzhou", PathPrefix: "scope", Client: c})
		if err != nil {
			t.Fatal(err)
		}
		first, err := disk.ListPage(t.Context(), "root", filesystem.WithPageSize(1000))
		if err != nil {
			t.Fatal(err)
		}
		pages, err := PrefetchDirectories(t.Context(), disk, "root", first, 0)
		if err != nil {
			t.Fatal(err)
		}
		if count < 16 || count > 4000 {
			if pages != nil {
				t.Fatalf("unexpected index for %d directories", count)
			}
			continue
		}
		want := count
		if count <= 1000 {
			want++
		}
		if len(pages) != want {
			t.Fatalf("%d directories: got %d pages, want %d", count, len(pages), want)
		}
		for i := range count {
			dir := fmt.Sprintf("root/dir-%04d", i)
			items := pages[dir].Items
			if len(items) != 1 || items[0].Path != dir+"/文档" || items[0].Size != 3 {
				t.Fatalf("%s: %#v", dir, items)
			}
		}
	}
}
