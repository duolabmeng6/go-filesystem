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

func PrefetchDirectories[T filesystem.Adapter](ctx context.Context, disk *filesystem.Disk, root, cursor string, current filesystem.Page, offset int) (map[string]filesystem.Page, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if disk == nil || offset < 0 {
		return nil, false, errors.New("objectlist: invalid directory prefetch arguments")
	}
	a := disk.Adapter()
	if wrapped, ok := a.(interface{ Unwrap() filesystem.Adapter }); ok {
		a = wrapped.Unwrap()
	}
	if _, ok := a.(T); !ok {
		return nil, false, nil
	}
	// 始终通过原盘发起请求，以保留路径前缀等约束。
	return prefetchDirectories(ctx, disk, root, cursor, current, offset)
}

func prefetchDirectories(ctx context.Context, disk *filesystem.Disk, root, cursor string, current filesystem.Page, offset int) (map[string]filesystem.Page, bool, error) {
	if offset >= len(current.Items) {
		return nil, false, nil
	}
	dirs := 0
	for _, item := range current.Items[offset:] {
		if item.Type == filesystem.EntryDirectory {
			dirs++
		}
	}
	if dirs < minPrefetchDirectories {
		return nil, false, nil
	}
	if cursor != "" && current.NextCursor == "" && dirs < defaultPageSize/2 {
		current.Items = current.Items[offset:]
		name := firstDirectory(root, current.Items)
		if name == "" {
			return nil, false, nil
		}
		ctx = context.WithValue(ctx, tailStart{}, name)
	}
	pages, err := fetchTree(ctx, disk, root, cursor, current)
	return pages, true, err
}

type tailStart struct{}

// StartAfter attaches the scoped prefix only after disk decorators have run.
func StartAfter(ctx context.Context, prefix string) *string {
	name, ok := ctx.Value(tailStart{}).(string)
	if !ok {
		return nil
	}
	key := prefix + name
	return &key
}

// A bare name precedes both its marker and all descendants, even for a and a.b.
func firstDirectory(root string, items []filesystem.Entry) string {
	prefix, _ := Parameters(root, defaultPageSize)
	first := ""
	for _, item := range items {
		if item.Type != filesystem.EntryDirectory {
			continue
		}
		name, ok := strings.CutPrefix(item.Path, prefix)
		clean, err := filesystem.NormalizePath(name)
		if !ok || err != nil || name == "" || name != clean || strings.Contains(name, "/") {
			return ""
		}
		if first == "" || name < first {
			first = name
		}
	}
	return first
}

var ErrStartAfterUnsupported = errors.New("objectlist: start-after unsupported")

func UnsupportedStartAfter(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusNotImplemented
}

func fetchTree(ctx context.Context, disk *filesystem.Disk, root, cursor string, current filesystem.Page) (map[string]filesystem.Page, error) {
	// A recursive token is unrelated to the delimiter token in the walk.
	// Only use a complete enumeration. Cap speculative work even on empty pages.
	var flat filesystem.Page
	seen := make(map[string]struct{})
	limit := maxPrefetchPages
	_, tail := ctx.Value(tailStart{}).(string)
	if tail {
		limit = 1
	}
	for range limit {
		page, err := disk.ListPage(ctx, root, filesystem.WithRecursive(true), filesystem.WithPageSize(defaultPageSize), filesystem.WithCursor(flat.NextCursor))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			// A bucket policy may allow only listings with a delimiter.
			var response interface{ HTTPStatusCode() int }
			if tail && errors.Is(err, ErrStartAfterUnsupported) {
				return nil, nil
			}
			if errors.As(err, &response) && (response.HTTPStatusCode() == http.StatusForbidden || (tail && UnsupportedStartAfter(response.HTTPStatusCode()))) {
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
			return indexDirectoryPages(root, cursor, current, flat), nil
		}
	}
	return nil, nil
}

// A truncated listing cannot establish completeness of any implicit subtree.
// Rebuild only bounded, complete trees and keep the existing traversal cursor.
func indexDirectoryPages(root, cursor string, current, flat filesystem.Page) map[string]filesystem.Page {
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
	if cursor != "" || current.NextCursor != "" {
		// The root must always advance through its real delimiter pages. A global
		// lexical sort can differ from the per-page ordering around "/" and ".".
		for _, item := range current.Items {
			if item.Type == filesystem.EntryDirectory {
				if _, ok := pages[item.Path]; !ok {
					return nil
				}
			}
		}
		delete(pages, root)
	} else if !slices.EqualFunc(current.Items, pages[root].Items, func(a, b filesystem.Entry) bool { return a.Path == b.Path && a.Type == b.Type }) {
		return nil
	}
	return pages
}
