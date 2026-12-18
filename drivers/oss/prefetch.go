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
	pages, err := objectlist.PrefetchDirectories[*Adapter](ctx, disk, root, first, offset)
	var serviceErr *aliyunoss.ServiceError
	if errors.As(err, &serviceErr) && serviceErr.StatusCode == http.StatusForbidden {
		return nil, nil
	}
	return pages, err
}
