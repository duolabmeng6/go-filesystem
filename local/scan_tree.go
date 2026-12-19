package local

import (
	"context"
	"fmt"
	"os"

	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/listing"
)

// ScanTree 在完整遍历期间保留各层的读取位置，避免每页重新遍历根目录。
func (a *Adapter) ScanTree(ctx context.Context, prefix string) (filesystem.EntryIterator, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := filesystem.NormalizePath(prefix)
	if err != nil {
		return nil, err
	}
	return listing.ScanTree(dir, dir, a.scanDirectory), nil
}

func (a *Adapter) scanDirectory(ctx context.Context, parent string) ([]os.FileInfo, error) {
	// 返回目录项后调用方可能暂停很久，进入时重新检查整条路径。
	root, err := os.Lstat(a.root)
	if err != nil {
		return nil, mapLocalError(err)
	}
	if !root.IsDir() {
		return nil, filesystem.ErrInvalidPath
	}
	dir, _, err := a.listRoot(parent)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, mapLocalError(err)
	}
	items := make([]os.FileInfo, len(entries))
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, filesystem.ErrInvalidPath
		}
		info, err := entry.Info()
		if err != nil {
			return nil, mapLocalError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink in listed directory", filesystem.ErrInvalidPath)
		}
		items[i] = info
	}
	return items, nil
}
