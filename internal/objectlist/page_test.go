package objectlist

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/duolabmeng6/go-filesystem"
)

// Compare the merge with the original files-first stable sort. Sizes and
// timestamps distinguish repeated file paths even when the keys are equal.
func FuzzPage(f *testing.F) {
	for _, seed := range []string{"", "a,b,c", "a,a.b,a", "a.b/,a/,/,a/", "目录,a,目录", "a.b,a,z,a,root/"} {
		f.Add(seed, seed, "cursor")
	}
	f.Fuzz(func(t *testing.T, keys, prefixes, cursor string) {
		files, dirs := strings.SplitN(keys, ",", 1000), strings.SplitN(prefixes, ",", 1000)
		want := make([]filesystem.Entry, 0, len(files)+len(dirs))
		timestamp := time.Unix(123, 0)
		for i, key := range files {
			if key == "" || key == "root/" {
				continue
			}
			item := filesystem.Entry{Path: key, Type: filesystem.EntryFile, Size: int64(i)}
			if i%2 == 0 {
				item.LastModified = timestamp
			}
			want = append(want, item)
		}
		for _, prefix := range dirs {
			if path := strings.TrimSuffix(prefix, "/"); path != "" {
				want = append(want, filesystem.Entry{Path: path, Type: filesystem.EntryDirectory})
			}
		}
		slices.SortStableFunc(want, func(a, b filesystem.Entry) int { return strings.Compare(a.Path, b.Path) })
		builder := NewPage("root/", len(files)+len(dirs))
		for i, key := range files {
			var modified *time.Time
			if i%2 == 0 {
				modified = &timestamp
			}
			builder.File(key, int64(i), modified)
		}
		for _, dir := range dirs {
			builder.Directory(dir)
		}
		got := builder.Finish(cursor)
		if got.NextCursor != cursor || got.Items == nil || !slices.Equal(got.Items, want) {
			t.Fatal("merge changed page order, metadata or cursor")
		}
	})
}
