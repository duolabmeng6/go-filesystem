package filesystem

import (
	"context"
	"crypto/sha256"
)

// SHA256Provider 从同一次元数据响应取得整个原始文件的摘要和长度。
type SHA256Provider interface {
	FullSHA256(context.Context, string) ([sha256.Size]byte, int64, error)
}

// FullSHA256 查询整个文件的 SHA-256 和长度，不下载正文。无法确认时返回错误。
func (d *Disk) FullSHA256(ctx context.Context, path string) ([sha256.Size]byte, int64, error) {
	var zero [sha256.Size]byte
	if err := ctx.Err(); err != nil {
		return zero, 0, err
	}
	name, err := normalizeNonEmptyPath(path)
	if err != nil {
		return zero, 0, newOpError("sha256", d.name, path, err)
	}
	adapter, key := d.readTarget(name)
	provider, ok := adapter.(SHA256Provider)
	if !ok {
		return zero, 0, ErrUnsupported
	}
	sum, size, err := provider.FullSHA256(ctx, key)
	if err != nil {
		return zero, 0, newOpError("sha256", d.name, name, err)
	}
	return sum, size, nil
}
