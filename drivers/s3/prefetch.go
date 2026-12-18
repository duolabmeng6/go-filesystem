package s3

import (
	"context"

	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/objectlist"
)

// PrefetchDirectories 为遍历 S3 子目录预读完整的目录页。first 应为 root
// 不带分隔符游标的首个非递归页，offset 是已处理的条目数。返回值以相对
// 存储盘的目录路径为键，仅可用于当前遍历的无游标请求。未命中的目录
// 仍需使用 disk.ListPage。非 S3 存储盘和不适合预读的目录返回 nil, nil。
func PrefetchDirectories(ctx context.Context, disk *filesystem.Disk, root string, first filesystem.Page, offset int) (map[string]filesystem.Page, error) {
	return objectlist.PrefetchDirectories[*Adapter](ctx, disk, root, first, offset)
}
