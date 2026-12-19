package oss

import (
	"context"
	"errors"
	"net/http"

	aliyunoss "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/objectlist"
)

// PrefetchDirectories 为遍历 OSS 子目录预读完整的目录页。first 应为 root
// 不带分隔符游标的首个非递归页，offset 是已处理的条目数。返回值以相对
// 存储盘的目录路径为键，仅可用于当前遍历的无游标请求。未命中的目录
// 仍需使用 disk.ListPage。非 OSS 存储盘和不适合预读的目录返回 nil, nil。
func PrefetchDirectories(ctx context.Context, disk *filesystem.Disk, root string, first filesystem.Page, offset int) (map[string]filesystem.Page, error) {
	pages, _, err := PrefetchDirectoryPage(ctx, disk, root, "", first, offset)
	return pages, err
}

// PrefetchDirectoryPage 接受任意一个非递归页，cursor 是取得该页时传给 ListPage 的游标。
// 预读使用独立的递归请求，短末页从剩余目录开始。根目录已分页时仅返回子目录，不能替代根目录的续页请求。
// 第二个返回值表示是否尝试了递归请求。未尝试时，调用方仍可在后续目录使用预读预算。
func PrefetchDirectoryPage(ctx context.Context, disk *filesystem.Disk, root, cursor string, page filesystem.Page, offset int) (map[string]filesystem.Page, bool, error) {
	pages, attempted, err := objectlist.PrefetchDirectories[*Adapter](ctx, disk, root, cursor, page, offset)
	var serviceErr *aliyunoss.ServiceError
	if errors.As(err, &serviceErr) && serviceErr.StatusCode == http.StatusForbidden {
		return nil, attempted, nil
	}
	return pages, attempted, err
}
