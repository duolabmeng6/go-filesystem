package filesystem

import (
	"context"
	"fmt"
	"io"
)

// ByteRange 使用从零开始的偏移和字节数。Size 为完整文件大小。
type ByteRange struct{ Start, Length, Size int64 }

// Header 校验范围并生成 HTTP Range 请求值。
func (r ByteRange) Header() (string, error) {
	if r.Start < 0 || r.Length <= 0 || r.Start >= r.Size || r.Length > r.Size-r.Start {
		return "", fmt.Errorf("invalid byte range: start=%d length=%d size=%d", r.Start, r.Length, r.Size)
	}
	return fmt.Sprintf("bytes=%d-%d", r.Start, r.Start+r.Length-1), nil
}

// RangeResponse 的 Partial 为 false 时，服务端忽略了范围请求，Body 从文件开头开始。
// 使用完毕后应关闭 Body。
type RangeResponse struct {
	Body        io.ReadCloser
	ContentType string
	Partial     bool
}

// RangeOpener 是支持单段读取的驱动可选接口。
type RangeOpener interface {
	OpenRange(context.Context, string, ByteRange) (RangeResponse, error)
}

// OpenRange 请求文件的一段，调用方须检查 Partial。未实现此接口的驱动返回 ErrUnsupported。
func (d *Disk) OpenRange(ctx context.Context, p string, r ByteRange) (RangeResponse, error) {
	if err := ctx.Err(); err != nil {
		return RangeResponse{}, err
	}
	name, err := normalizeNonEmptyPath(p)
	if err != nil {
		return RangeResponse{}, newOpError("open_range", d.name, p, err)
	}
	provider, key := d.rangeProvider(name)
	if provider == nil {
		return RangeResponse{}, newOpError("open_range", d.name, name, ErrUnsupported)
	}
	result, err := provider.OpenRange(ctx, key, r)
	return result, newOpError("open_range", d.name, name, err)
}

// SupportsRange 指示当前磁盘能否向存储服务发出单段读取请求。
func (d *Disk) SupportsRange() bool {
	provider, _ := d.rangeProvider("")
	return provider != nil
}

// 只穿过本包内可确定读取语义的包装层，不能跳过外部缓存或鉴权。
func (d *Disk) rangeProvider(key string) (RangeOpener, string) {
	adapter := d.adapter
	for {
		switch a := adapter.(type) {
		case *scopedAdapter:
			key, adapter = a.apply(key), a.adapter
		case *readOnlyAdapter:
			adapter = a.adapter
		default:
			provider, _ := adapter.(RangeOpener)
			return provider, key
		}
	}
}
