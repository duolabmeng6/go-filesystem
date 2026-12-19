package local

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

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
	return listing.ScanTreeBatches(dir, dir, a.scanDirectory), nil
}

const scanBatchSize = 256

func (a *Adapter) scanPath(parent string) (string, os.FileInfo, error) {
	root, err := os.Lstat(a.root)
	if err != nil {
		return "", nil, mapLocalError(err)
	}
	if !root.IsDir() {
		return "", nil, filesystem.ErrInvalidPath
	}
	if parent == "" {
		return a.root, root, nil
	}
	return a.existingDirectory(parent)
}

func (a *Adapter) scanDirectory(ctx context.Context, parent string) ([]os.FileInfo, listing.BatchReader, error) {
	dir, original, err := a.scanPath(parent)
	if err != nil {
		return nil, nil, err
	}
	// Windows 的 Lstat 延迟获取文件 ID，必须在暂停前记录原目录身份。
	if runtime.GOOS == "windows" && !os.SameFile(original, original) {
		return nil, nil, fmt.Errorf("%w: cannot identify scan directory", filesystem.ErrInvalidPath)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, mapLocalError(err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, nil, filesystem.ErrInvalidPath
		}
	}
	return a.scanBatch(ctx, dir, original, entries)
}

func (a *Adapter) scanBatch(ctx context.Context, dir string, original os.FileInfo, entries []os.DirEntry) ([]os.FileInfo, listing.BatchReader, error) {
	n := min(len(entries), scanBatchSize)
	items := make([]os.FileInfo, n)
	for i, entry := range entries[:n] {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		info, err := os.Lstat(dir + string(filepath.Separator) + entry.Name())
		if err != nil {
			return nil, nil, mapLocalError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, nil, fmt.Errorf("%w: symlink in listed directory", filesystem.ErrInvalidPath)
		}
		items[i] = info
	}
	if n == len(entries) {
		return items, nil, nil
	}
	rest := entries[n:]
	return items, func(ctx context.Context, parent string) ([]os.FileInfo, listing.BatchReader, error) {
		// 消费者可能暂停或遍历了子树，续读时重新检查根和各级目录。
		dir, current, err := a.scanPath(parent)
		if err != nil {
			return nil, nil, err
		}
		if !os.SameFile(original, current) {
			return nil, nil, fmt.Errorf("%w: directory replaced during scan", filesystem.ErrInvalidPath)
		}
		return a.scanBatch(ctx, dir, original, rest)
	}, nil
}
