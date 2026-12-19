// Package listing 为使用 ReadDir 的驱动提供按路径续页的目录遍历。
package listing

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/pathorder"
)

// Request 保存一次分页的游标和限制，不跨请求缓存目录。
type Request struct {
	cursor    string
	limit     int
	recursive bool
}

// New 在访问目录前解析游标。
func New(opts filesystem.ListOptions) (Request, error) {
	raw, err := base64.RawURLEncoding.DecodeString(opts.Cursor)
	if err != nil {
		return Request{}, fmt.Errorf("%w: invalid cursor", filesystem.ErrInvalidPath)
	}
	return Request{string(raw), opts.PageSize, opts.Recursive}, nil
}

// Read 从已校验的远端 dir 开始，返回以 prefix 为前缀的相对路径。
// readDir 负责权限、链接策略和错误映射，返回的切片会被原地筛选与排序。
func (r Request) Read(ctx context.Context, dir, prefix string, readDir func(string) ([]os.FileInfo, error)) (filesystem.Page, error) {
	if r.limit <= 0 {
		r.limit = 1000
	}
	it := walker{
		req: r,
		read: func(_ context.Context, dir string) ([]os.FileInfo, BatchReader, error) {
			items, err := readDir(dir)
			return items, nil, err
		},
	}
	it.stack = []frame{newFrame(dir, prefix, it.read)}
	page := filesystem.Page{Items: []filesystem.Entry{}}
	for {
		entry, err := it.Next(ctx)
		if err == io.EOF {
			return page, nil
		}
		if err != nil {
			return filesystem.Page{}, err
		}
		if len(page.Items) == r.limit {
			page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(page.Items[r.limit-1].Path))
			return page, nil
		}
		if len(page.Items) == 0 {
			page.Items = make([]filesystem.Entry, 0, min(it.firstSize, r.limit))
		}
		page.Items = append(page.Items, entry)
	}
}

// ScanTree 从已校验的目录开始深度优先遍历。每层只读取一次，调用者结束时应关闭迭代器。
// read 必须返回可原地排序的完整目录，不能用 io.EOF 表示读取失败。
func ScanTree(dir, prefix string, read func(context.Context, string) ([]os.FileInfo, error)) filesystem.EntryIterator {
	return ScanTreeBatches(dir, prefix, func(ctx context.Context, dir string) ([]os.FileInfo, BatchReader, error) {
		items, err := read(ctx, dir)
		return items, nil, err
	})
}

// BatchReader 返回可原地排序的一批目录项及下一批读取函数，末批返回 nil 续读函数。
// 各批名称范围必须严格递增，出错或取消时应允许从原位置重试。
type BatchReader func(context.Context, string) ([]os.FileInfo, BatchReader, error)

// ScanTreeBatches 按深度优先顺序遍历分批读取元数据的目录。
func ScanTreeBatches(dir, prefix string, read BatchReader) filesystem.EntryIterator {
	return &walker{req: Request{recursive: true}, stack: []frame{newFrame(dir, prefix, read)}, read: read}
}

type frame struct {
	dir, prefix string
	items       []os.FileInfo
	next        BatchReader
}

func newFrame(dir, prefix string, read BatchReader) frame {
	if prefix != "" {
		prefix += "/"
	}
	return frame{dir: dir, prefix: prefix, next: read}
}

type walker struct {
	req       Request
	stack     []frame
	read      BatchReader
	firstSize int
}

func (w *walker) Close() error {
	w.stack = nil
	w.read = nil
	return nil
}

func (w *walker) Next(ctx context.Context) (filesystem.Entry, error) {
	for len(w.stack) > 0 {
		if err := ctx.Err(); err != nil {
			return filesystem.Entry{}, err
		}
		f := &w.stack[len(w.stack)-1]
		for len(f.items) == 0 && f.next != nil {
			list, next, err := f.next(ctx, f.dir)
			if errors.Is(err, io.EOF) {
				return filesystem.Entry{}, io.ErrUnexpectedEOF
			}
			if err != nil {
				return filesystem.Entry{}, err
			}
			if err := ctx.Err(); err != nil {
				return filesystem.Entry{}, err
			}
			f.items = w.req.prepare(f.prefix, list)
			f.next = next
			if len(w.stack) == 1 {
				w.firstSize = len(f.items)
			}
		}
		if len(f.items) == 0 {
			*f = frame{}
			w.stack = w.stack[:len(w.stack)-1]
			continue
		}
		v := f.items[0]
		name := v.Name()
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			return filesystem.Entry{}, filesystem.ErrInvalidPath
		}
		f.items = f.items[1:]
		p := f.prefix + name
		after := p > w.req.cursor
		if w.req.recursive && w.req.cursor != "" {
			after = pathorder.Compare(p, w.req.cursor) > 0
		}
		isDir := v.IsDir()
		if w.req.recursive && isDir && v.Mode()&os.ModeSymlink == 0 && (after || w.req.cursor == p || strings.HasPrefix(w.req.cursor, p+"/")) {
			w.stack = append(w.stack, newFrame(path.Join(f.dir, name), p, w.read))
		}
		if after {
			kind := filesystem.EntryFile
			if isDir {
				kind = filesystem.EntryDirectory
			}
			return filesystem.Entry{Path: p, Type: kind, Size: v.Size(), LastModified: v.ModTime()}, nil
		}
	}
	return filesystem.Entry{}, io.EOF
}

func (r Request) prepare(prefix string, list []os.FileInfo) []os.FileInfo {
	// 只剔除游标之前的兄弟。递归时必须保留同名目录以读取其未访问的子项。
	if rest, ok := strings.CutPrefix(r.cursor, prefix); ok && rest != "" {
		boundary, _, _ := strings.Cut(rest, "/")
		list = slices.DeleteFunc(list, func(info os.FileInfo) bool {
			name := info.Name()
			return name < boundary || (!r.recursive && name == boundary)
		})
	}
	if r.limit == 1 && !r.recursive && r.cursor == "" && len(list) > 2 {
		// 首页连接检测只消费第一项和用于判断续页的第二项。相同名称保留原顺序。
		first, second := list[0], list[1]
		if compareName(second, first) < 0 {
			first, second = second, first
		}
		for _, item := range list[2:] {
			if compareName(item, second) < 0 {
				if compareName(item, first) < 0 {
					first, second = item, first
				} else {
					second = item
				}
			}
		}
		list = []os.FileInfo{first, second}
	} else if !slices.IsSortedFunc(list, compareName) {
		slices.SortStableFunc(list, compareName)
	}
	return list
}

func compareName(a, b os.FileInfo) int { return strings.Compare(a.Name(), b.Name()) }
