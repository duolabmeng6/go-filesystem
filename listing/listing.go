// Package listing 为使用 ReadDir 的驱动提供按路径续页的目录遍历。
package listing

import (
	"context"
	"encoding/base64"
	"fmt"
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
	var page filesystem.Page
	var walk func(string, string) error
	walk = func(dir, prefix string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		list, err := readDir(dir)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if prefix != "" {
			prefix += "/"
		}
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
		if page.Items == nil {
			page.Items = make([]filesystem.Entry, 0, min(len(list), r.limit))
		}
		for _, v := range list {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := v.Name()
			if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
				return filesystem.ErrInvalidPath
			}
			p := prefix + name
			after := p > r.cursor
			if r.recursive && r.cursor != "" {
				after = pathorder.Compare(p, r.cursor) > 0
			}
			if after {
				if len(page.Items) == r.limit {
					page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(page.Items[r.limit-1].Path))
					return nil
				}
				kind := filesystem.EntryFile
				if v.IsDir() {
					kind = filesystem.EntryDirectory
				}
				page.Items = append(page.Items, filesystem.Entry{Path: p, Type: kind, Size: v.Size(), LastModified: v.ModTime()})
			}
			if !r.recursive || !v.IsDir() || v.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if after || r.cursor == p || strings.HasPrefix(r.cursor, p+"/") {
				if err := walk(path.Join(dir, name), p); err != nil {
					return err
				}
			}
			if page.NextCursor != "" {
				return nil
			}
		}
		return ctx.Err()
	}
	if err := walk(dir, prefix); err != nil {
		return filesystem.Page{}, err
	}
	return page, nil
}

func compareName(a, b os.FileInfo) int { return strings.Compare(a.Name(), b.Name()) }
