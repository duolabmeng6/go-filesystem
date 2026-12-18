package objectlist

import (
	"slices"
	"strings"
	"time"

	"github.com/duolabmeng6/go-filesystem"
)

func Parameters(prefix string, size int) (string, int) {
	if prefix != "" {
		prefix += "/"
	}
	if size <= 0 || size > defaultPageSize {
		size = defaultPageSize
	}
	return prefix, size
}

type PageBuilder struct {
	prefix string
	items  []filesystem.Entry
}

func NewPage(prefix string, capacity int) PageBuilder {
	return PageBuilder{prefix, make([]filesystem.Entry, 0, capacity)}
}

func (b *PageBuilder) File(key string, size int64, modified *time.Time) {
	if key == "" || key == b.prefix {
		return
	}
	file := filesystem.Entry{Path: key, Type: filesystem.EntryFile, Size: size}
	if modified != nil {
		file.LastModified = *modified
	}
	b.items = append(b.items, file)
}

func (b *PageBuilder) Directory(prefix string) {
	if dir := strings.TrimSuffix(prefix, "/"); dir != "" {
		b.items = append(b.items, filesystem.Entry{Path: dir, Type: filesystem.EntryDirectory})
	}
}

func (b *PageBuilder) Finish(cursor string) filesystem.Page {
	// Providers return files and prefixes separately. Keep the file first on ties.
	if !slices.IsSortedFunc(b.items, comparePath) {
		slices.SortStableFunc(b.items, comparePath)
	}
	return filesystem.Page{Items: b.items, NextCursor: cursor}
}

func comparePath(a, b filesystem.Entry) int { return strings.Compare(a.Path, b.Path) }
