package local

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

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

func (a *Adapter) scanDirectory(ctx context.Context, parent string) ([]os.FileInfo, listing.BatchReader, error) {
	dir, err := a.openScanDirectory(parent)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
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
	// 多批续读时要核对目录身份。
	var original os.FileInfo
	if len(entries) > scanBatchSize {
		original, err = dir.Stat()
		if err != nil {
			return nil, nil, mapLocalError(err)
		}
	}
	slices.SortFunc(entries, func(x, y os.DirEntry) int { return strings.Compare(x.Name(), y.Name()) })
	return a.scanBatch(ctx, dir, original, entries)
}

func (a *Adapter) scanBatch(ctx context.Context, dir *os.File, original os.FileInfo, entries []os.DirEntry) ([]os.FileInfo, listing.BatchReader, error) {
	n := min(len(entries), scanBatchSize)
	items := make([]os.FileInfo, n)
	for i, entry := range entries[:n] {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		info, err := scanItem(dir, entry.Name())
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
		dir, err := a.openScanDirectory(parent)
		if err != nil {
			return nil, nil, err
		}
		defer dir.Close()
		current, err := dir.Stat()
		if err != nil {
			return nil, nil, mapLocalError(err)
		}
		if !os.SameFile(original, current) {
			return nil, nil, fmt.Errorf("%w: directory replaced during scan", filesystem.ErrInvalidPath)
		}
		return a.scanBatch(ctx, dir, original, rest)
	}, nil
}
