// Package objectlist implements bounded prefix listings shared by OSS and S3.
package objectlist

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/duolabmeng6/go-filesystem"
)

const (
	defaultPageSize        = 1000
	minPrefetchDirectories = 16
	maxPrefetchPages       = 4
	maxPrefetchObjects     = maxPrefetchPages * defaultPageSize
)

func PrefetchDirectories[T filesystem.Adapter](ctx context.Context, disk *filesystem.Disk, root string, first filesystem.Page, offset int) (map[string]filesystem.Page, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if disk == nil || offset < 0 {
		return nil, errors.New("objectlist: invalid directory prefetch arguments")
	}
	a := disk.Adapter()
	if wrapped, ok := a.(interface{ Unwrap() filesystem.Adapter }); ok {
		a = wrapped.Unwrap()
	}
	if _, ok := a.(T); !ok {
		return nil, nil
	}
	// 始终通过原盘发起请求，以保留路径前缀等约束。
	return prefetchDirectories(ctx, disk, root, first, offset)
}

func prefetchDirectories(ctx context.Context, disk *filesystem.Disk, root string, first filesystem.Page, offset int) (map[string]filesystem.Page, error) {
	if offset >= len(first.Items) {
		return nil, nil
	}
	dirs := 0
	for _, item := range first.Items[offset:] {
		if item.Type == filesystem.EntryDirectory {
			dirs++
		}
	}
	if dirs < minPrefetchDirectories {
		return nil, nil
	}
	// A recursive token is unrelated to the delimiter token in the walk.
	// Only use a complete enumeration. Cap speculative work even on empty pages.
	var flat filesystem.Page
	seen := make(map[string]struct{})
	for range maxPrefetchPages {
		page, err := disk.ListPage(ctx, root, filesystem.WithRecursive(true), filesystem.WithPageSize(defaultPageSize), filesystem.WithCursor(flat.NextCursor))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			// A bucket policy may allow only listings with a delimiter.
			var response interface{ HTTPStatusCode() int }
			if errors.As(err, &response) && response.HTTPStatusCode() == http.StatusForbidden {
				return nil, nil
			}
			return nil, err
		}
		if page.NextCursor != "" {
			if _, exists := seen[page.NextCursor]; exists {
				return nil, filesystem.ErrPaginationCursorLoop
			}
			seen[page.NextCursor] = struct{}{}
		}
		if len(page.Items) > defaultPageSize {
			return nil, nil
		}
		flat.Items = append(flat.Items, page.Items...)
		flat.NextCursor = page.NextCursor
		if flat.NextCursor == "" {
			return indexDirectoryPages(root, first, flat), nil
		}
	}
	return nil, nil
}

// A truncated listing cannot establish completeness of any implicit subtree.
// Rebuild only bounded, complete trees and keep the existing traversal cursor.
func indexDirectoryPages(root string, first, flat filesystem.Page) map[string]filesystem.Page {
	if flat.NextCursor != "" || len(flat.Items) > maxPrefetchObjects {
		return nil
	}
	pages := make(map[string]filesystem.Page)
	appendEntry := func(parent string, e filesystem.Entry) {
		page := pages[parent]
		page.Items = append(page.Items, e)
		pages[parent] = page
	}
	seen := make(map[string]struct{}, len(flat.Items))
	for _, item := range flat.Items {
		if _, duplicate := seen[item.Path]; duplicate {
			return nil
		}
		seen[item.Path] = struct{}{}
		p := strings.TrimSuffix(item.Path, "/")
		clean, err := filesystem.NormalizePath(p)
		if err != nil || clean != p || strings.TrimSpace(p) != p || item.Type != filesystem.EntryFile || p == root || (root != "" && !strings.HasPrefix(p, root+"/")) {
			return nil
		}
		parent := root
		for i := len(root); i < len(item.Path); i++ {
			if item.Path[i] != '/' || i == len(root) {
				continue
			}
			dir := item.Path[:i]
			if _, exists := pages[dir]; !exists {
				// The root page is separate from the bounded child index.
				if len(pages) >= maxPrefetchObjects+1 {
					return nil
				}
				pages[dir] = filesystem.Page{}
				appendEntry(parent, filesystem.Entry{Path: dir, Type: filesystem.EntryDirectory})
			}
			parent = dir
		}
		if p == item.Path {
			appendEntry(parent, item)
		}
	}
	for key, page := range pages {
		// A directory marker may occupy one provider slot even though the adapter
		// strips it. Keep the remote page boundary for large directories.
		if key != root && len(page.Items) >= defaultPageSize {
			delete(pages, key)
			continue
		}
		slices.SortStableFunc(page.Items, func(a, b filesystem.Entry) int {
			if a.Path == b.Path && a.Type != b.Type {
				if a.Type == filesystem.EntryFile {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Path, b.Path)
		})
	}
	if first.NextCursor != "" {
		// The root must always advance through its real delimiter pages. A global
		// lexical sort can differ from the per-page ordering around "/" and ".".
		for _, item := range first.Items {
			if item.Type == filesystem.EntryDirectory {
				if _, ok := pages[item.Path]; !ok {
					return nil
				}
			}
		}
		delete(pages, root)
	} else if !slices.EqualFunc(first.Items, pages[root].Items, func(a, b filesystem.Entry) bool { return a.Path == b.Path && a.Type == b.Type }) {
		return nil
	}
	return pages
}
