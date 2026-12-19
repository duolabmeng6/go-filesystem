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
	// 文件、前缀通常各自有序。已经有序的单类页面无需创建排序索引。
	for i := 1; i < len(b.items); i++ {
		if b.items[i].Path < b.items[i-1].Path {
			sortPage(b.items, i)
			break
		}
	}
	return filesystem.Page{Items: b.items, NextCursor: cursor}
}

func sortPage(items []filesystem.Entry, split int) {
	if len(items) > defaultPageSize {
		slices.SortStableFunc(items, func(a, b filesystem.Entry) int { return strings.Compare(a.Path, b.Path) })
		return
	}
	// 只移动索引，避免稳定排序反复交换包含时间和路径的完整条目。
	var indices [defaultPageSize]uint16
	order := indices[:len(items)]
	left, right := 0, split
	for i := range order {
		if right == len(items) || left < split && items[left].Path <= items[right].Path {
			order[i] = uint16(left)
			left++
		} else {
			order[i] = uint16(right)
			right++
		}
	}
	// 非标准服务可能乱序，去掉目录尾斜杠也会改变 a.b/ 和 a/ 的顺序。
	for i := 1; i < len(order); i++ {
		if items[order[i]].Path < items[order[i-1]].Path {
			slices.SortFunc(order, func(a, b uint16) int {
				if diff := strings.Compare(items[a].Path, items[b].Path); diff != 0 {
					return diff
				}
				return int(a) - int(b)
			})
			break
		}
	}
	// 沿置换环原地写回，同路径时保留服务端次序。
	for start, src := range order {
		if int(src) == start {
			continue
		}
		saved := items[start]
		at := start
		for int(order[at]) != start {
			next := int(order[at])
			items[at] = items[next]
			order[at] = uint16(at)
			at = next
		}
		items[at] = saved
		order[at] = uint16(at)
	}
}
