package filesystem

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const deleteDirectoryBatchSize = 1000

type Disk struct {
	name    string
	adapter Adapter
}

type DiskOption func(*Disk)

func WithDiskName(name string) DiskOption {
	return func(d *Disk) {
		d.name = name
	}
}

func NewDisk(adapter Adapter, opts ...DiskOption) *Disk {
	d := &Disk{adapter: adapter}
	for _, opt := range opts {
		if opt != nil {
			opt(d)
		}
	}
	return d
}

func (d *Disk) Name() string {
	return d.name
}

func (d *Disk) Adapter() Adapter {
	return d.adapter
}

func (d *Disk) withName(name string) *Disk {
	if d.name == name {
		return d
	}
	clone := *d
	clone.name = name
	return &clone
}

func (d *Disk) Put(ctx context.Context, path string, data []byte, opts ...WriteOption) error {
	return d.Write(ctx, path, bytes.NewReader(data), opts...)
}

func (d *Disk) Write(ctx context.Context, p string, r io.Reader, opts ...WriteOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return newOpError("write", d.name, p, err)
	}
	options, err := applyWriteOptions(opts)
	if err != nil {
		return newOpError("write", d.name, normalized, err)
	}
	if r == nil {
		return newOpError("write", d.name, normalized, fmt.Errorf("%w: nil reader", ErrInvalidPath))
	}
	return newOpError("write", d.name, normalized, d.adapter.Write(ctx, normalized, r, options))
}

func (d *Disk) CreateMultipartUpload(ctx context.Context, p string, opts ...WriteOption) (MultipartUpload, error) {
	if err := ctx.Err(); err != nil {
		return MultipartUpload{}, err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return MultipartUpload{}, newOpError("create multipart upload", d.name, p, err)
	}
	options, err := applyWriteOptions(opts)
	if err != nil {
		return MultipartUpload{}, newOpError("create multipart upload", d.name, normalized, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return MultipartUpload{}, newOpError("create multipart upload", d.name, normalized, ErrReadOnly)
	}
	uploader, ok := d.adapter.(MultipartUploader)
	if !ok || !d.adapter.Capabilities().Has(CapabilityMultipart) {
		return MultipartUpload{}, newOpError("create multipart upload", d.name, normalized, ErrUnsupported)
	}
	upload, err := uploader.CreateMultipartUpload(ctx, normalized, options)
	return upload, newOpError("create multipart upload", d.name, normalized, err)
}

func (d *Disk) UploadPart(ctx context.Context, p string, uploadID string, partNumber int, r io.Reader, size int64) (MultipartUploadPart, error) {
	if err := ctx.Err(); err != nil {
		return MultipartUploadPart{}, err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return MultipartUploadPart{}, newOpError("upload part", d.name, p, err)
	}
	if strings.TrimSpace(uploadID) == "" {
		return MultipartUploadPart{}, newOpError("upload part", d.name, normalized, fmt.Errorf("%w: upload id is required", ErrInvalidPath))
	}
	if partNumber < 1 || partNumber > 10000 {
		return MultipartUploadPart{}, newOpError("upload part", d.name, normalized, fmt.Errorf("%w: part number must be between 1 and 10000", ErrInvalidPath))
	}
	if size < -1 {
		return MultipartUploadPart{}, newOpError("upload part", d.name, normalized, fmt.Errorf("%w: part size must be -1 or greater", ErrInvalidPath))
	}
	if r == nil {
		return MultipartUploadPart{}, newOpError("upload part", d.name, normalized, fmt.Errorf("%w: nil reader", ErrInvalidPath))
	}
	if isReadOnlyAdapter(d.adapter) {
		return MultipartUploadPart{}, newOpError("upload part", d.name, normalized, ErrReadOnly)
	}
	uploader, ok := d.adapter.(MultipartUploader)
	if !ok || !d.adapter.Capabilities().Has(CapabilityMultipart) {
		return MultipartUploadPart{}, newOpError("upload part", d.name, normalized, ErrUnsupported)
	}
	part, err := uploader.UploadPart(ctx, normalized, uploadID, partNumber, r, size)
	return part, newOpError("upload part", d.name, normalized, err)
}

func (d *Disk) ListMultipartUploadParts(ctx context.Context, p string, uploadID string) ([]MultipartUploadPart, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return nil, newOpError("list multipart upload parts", d.name, p, err)
	}
	if strings.TrimSpace(uploadID) == "" {
		return nil, newOpError("list multipart upload parts", d.name, normalized, fmt.Errorf("%w: upload id is required", ErrInvalidPath))
	}
	uploader, ok := d.adapter.(MultipartUploader)
	if !ok || !d.adapter.Capabilities().Has(CapabilityMultipart) {
		return nil, newOpError("list multipart upload parts", d.name, normalized, ErrUnsupported)
	}
	parts, err := uploader.ListMultipartUploadParts(ctx, normalized, uploadID)
	return parts, newOpError("list multipart upload parts", d.name, normalized, err)
}

func (d *Disk) CompleteMultipartUpload(ctx context.Context, p string, uploadID string, parts []MultipartUploadPart, opts ...WriteOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return newOpError("complete multipart upload", d.name, p, err)
	}
	if strings.TrimSpace(uploadID) == "" {
		return newOpError("complete multipart upload", d.name, normalized, fmt.Errorf("%w: upload id is required", ErrInvalidPath))
	}
	options, err := applyWriteOptions(opts)
	if err != nil {
		return newOpError("complete multipart upload", d.name, normalized, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError("complete multipart upload", d.name, normalized, ErrReadOnly)
	}
	uploader, ok := d.adapter.(MultipartUploader)
	if !ok || !d.adapter.Capabilities().Has(CapabilityMultipart) {
		return newOpError("complete multipart upload", d.name, normalized, ErrUnsupported)
	}
	return newOpError("complete multipart upload", d.name, normalized, uploader.CompleteMultipartUpload(ctx, normalized, uploadID, parts, options))
}

func (d *Disk) AbortMultipartUpload(ctx context.Context, p string, uploadID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return newOpError("abort multipart upload", d.name, p, err)
	}
	if strings.TrimSpace(uploadID) == "" {
		return newOpError("abort multipart upload", d.name, normalized, fmt.Errorf("%w: upload id is required", ErrInvalidPath))
	}
	uploader, ok := d.adapter.(MultipartUploader)
	if !ok || !d.adapter.Capabilities().Has(CapabilityMultipart) {
		return newOpError("abort multipart upload", d.name, normalized, ErrUnsupported)
	}
	return newOpError("abort multipart upload", d.name, normalized, uploader.AbortMultipartUpload(ctx, normalized, uploadID))
}

func (d *Disk) Get(ctx context.Context, p string) ([]byte, error) {
	rc, err := d.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		normalized, _ := NormalizePath(p)
		return nil, newOpError("get", d.name, normalized, err)
	}
	return data, nil
}

// 只穿过本包内可确定读取语义的包装层，不能跳过外部缓存或鉴权。
func (d *Disk) readTarget(key string) (Adapter, string) {
	adapter := d.adapter
	for {
		switch a := adapter.(type) {
		case *scopedAdapter:
			key, adapter = a.apply(key), a.adapter
		case *readOnlyAdapter:
			adapter = a.adapter
		default:
			return adapter, key
		}
	}
}

// InfoOpener 在同一次完整读取中取得文件流、类型和元数据。
type InfoOpener interface {
	OpenWithInfo(context.Context, string) (RangeResponse, FileInfo, error)
}

// SupportsOpenWithInfo 表示可以从文件流的响应取得元数据，无需单独 Stat。
func (d *Disk) SupportsOpenWithInfo() bool {
	adapter, _ := d.readTarget("")
	_, ok := adapter.(InfoOpener)
	return ok
}

// OpenWithInfo 仅打开文件。目录标记和仅存在子项的前缀需通过 Stat 判断。
// 返回的文件名相对于当前磁盘，调用方负责关闭 Body。
func (d *Disk) OpenWithInfo(ctx context.Context, p string) (RangeResponse, FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return RangeResponse{}, FileInfo{}, err
	}
	name, err := normalizeNonEmptyPath(p)
	if err != nil {
		return RangeResponse{}, FileInfo{}, newOpError("open", d.name, p, err)
	}
	adapter, key := d.readTarget(name)
	provider, ok := adapter.(InfoOpener)
	if !ok {
		return RangeResponse{}, FileInfo{}, newOpError("open", d.name, name, ErrUnsupported)
	}
	result, info, err := provider.OpenWithInfo(ctx, key)
	if err == nil && (result.Body == nil || result.Partial || info.IsDir || info.Path != key) {
		err = errors.New("inconsistent full file response")
	}
	if err != nil {
		if result.Body != nil {
			err = errors.Join(err, result.Body.Close())
		}
		return RangeResponse{}, FileInfo{}, newOpError("open", d.name, name, err)
	}
	info.Path = name
	return result, info, nil
}

func (d *Disk) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	rc, _, err := d.open(ctx, p, false)
	return rc, err
}

// OpenWithContentType 同时取得原始流和本次读取附带的 MIME 类型。
// 驱动不提供类型时返回空字符串，不额外读取文件或请求元数据。
func (d *Disk) OpenWithContentType(ctx context.Context, p string) (io.ReadCloser, string, error) {
	return d.open(ctx, p, true)
}

func (d *Disk) open(ctx context.Context, p string, withType bool) (io.ReadCloser, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return nil, "", newOpError("open", d.name, p, err)
	}
	if provider, ok := d.adapter.(interface {
		OpenWithContentType(context.Context, string) (io.ReadCloser, string, error)
	}); ok && withType {
		rc, mime, err := provider.OpenWithContentType(ctx, normalized)
		return rc, mime, newOpError("open", d.name, normalized, err)
	}
	rc, err := d.adapter.Open(ctx, normalized)
	return rc, "", newOpError("open", d.name, normalized, err)
}

func (d *Disk) Delete(ctx context.Context, p string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return newOpError("delete", d.name, p, err)
	}
	return newOpError("delete", d.name, normalized, d.adapter.Delete(ctx, normalized))
}

func (d *Disk) DeleteIfExists(ctx context.Context, p string) error {
	err := d.Delete(ctx, p)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (d *Disk) DeleteMany(ctx context.Context, paths []string, opts ...DeleteOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	options := applyDeleteOptions(opts)
	normalizedPaths := make([]string, 0, len(paths))
	var multi MultiError
	multi.Op = "delete many"
	for _, p := range paths {
		normalized, err := normalizeNonEmptyPath(p)
		if err != nil {
			multi.Errors = append(multi.Errors, PathError{Path: p, Err: err})
			continue
		}
		normalizedPaths = append(normalizedPaths, normalized)
	}
	if len(normalizedPaths) > 0 && options.IgnoreMissing {
		if bulk, ok := d.adapter.(BulkDeleter); ok {
			err := bulk.DeleteMany(ctx, normalizedPaths, options)
			if err == nil {
				if len(multi.Errors) == 0 {
					return nil
				}
				return &multi
			}
			if !errors.Is(err, ErrUnsupported) {
				return err
			}
		}
	}
	for _, p := range normalizedPaths {
		err := d.Delete(ctx, p)
		if err == nil {
			continue
		}
		if options.IgnoreMissing && errors.Is(err, ErrNotFound) {
			continue
		}
		multi.Errors = append(multi.Errors, PathError{Path: p, Err: err})
	}
	if len(multi.Errors) == 0 {
		return nil
	}
	return &multi
}

func (d *Disk) Exists(ctx context.Context, p string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return false, newOpError("exists", d.name, p, err)
	}
	exists, err := d.adapter.Exists(ctx, normalized)
	if errors.Is(err, ErrNotFound) || (err == nil && !exists) {
		exists, err = d.probePrefix(ctx, normalized, false)
	}
	return exists, newOpError("exists", d.name, normalized, err)
}

func (d *Disk) Missing(ctx context.Context, p string) (bool, error) {
	exists, err := d.Exists(ctx, p)
	if err != nil {
		return false, err
	}
	return !exists, nil
}

func (d *Disk) Copy(ctx context.Context, src string, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := normalizeNonEmptyPath(src)
	if err != nil {
		return newOpError("copy", d.name, src, err)
	}
	destination, err := normalizeNonEmptyPath(dst)
	if err != nil {
		return newOpError("copy", d.name, dst, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError("copy", d.name, destination, ErrReadOnly)
	}
	if dir, err := d.probePrefix(ctx, source, true); err != nil {
		return newOpError("copy", d.name, source, err)
	} else if dir {
		return newOpError("copy", d.name, destination, d.copyPrefixDirectory(ctx, source, destination))
	}
	if d.adapter.Capabilities().Has(CapabilityCopy) {
		copier, ok := d.adapter.(Copier)
		if !ok {
			return newOpError("copy", d.name, destination, ErrUnsupported)
		}
		return newOpError("copy", d.name, destination, copier.Copy(ctx, source, destination))
	}
	rc, err := d.adapter.Open(ctx, source)
	if err != nil {
		return newOpError("copy", d.name, source, err)
	}
	defer rc.Close()
	return newOpError("copy", d.name, destination, d.adapter.Write(ctx, destination, rc, DefaultWriteOptions()))
}

func (d *Disk) Move(ctx context.Context, src string, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := normalizeNonEmptyPath(src)
	if err != nil {
		return newOpError("move", d.name, src, err)
	}
	destination, err := normalizeNonEmptyPath(dst)
	if err != nil {
		return newOpError("move", d.name, dst, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError("move", d.name, destination, ErrReadOnly)
	}
	if dir, err := d.probePrefix(ctx, source, true); err != nil {
		return newOpError("move", d.name, source, err)
	} else if dir {
		return newOpError("move", d.name, destination, d.movePrefixDirectory(ctx, source, destination))
	}
	if d.adapter.Capabilities().Has(CapabilityMove) {
		mover, ok := d.adapter.(Mover)
		if !ok {
			return newOpError("move", d.name, destination, ErrUnsupported)
		}
		return newOpError("move", d.name, destination, mover.Move(ctx, source, destination))
	}
	if err := d.Copy(ctx, source, destination); err != nil {
		return err
	}
	if err := d.adapter.Delete(ctx, source); err != nil {
		return &OpError{
			Op:      "move",
			Disk:    d.name,
			Path:    source,
			Partial: true,
			Err:     fmt.Errorf("%w: copy succeeded but deleting source failed; source and destination may both exist: %v", ErrPartialFailure, err),
		}
	}
	return nil
}

// CopyNoReplace copies a file without replacing an existing destination.
// It returns ErrUnsupported when the adapter cannot guarantee this behavior.
func (d *Disk) CopyNoReplace(ctx context.Context, src, dst string) error {
	return d.noReplace(ctx, src, dst, false)
}

// MoveNoReplace moves an entry without replacing an existing destination.
// It returns ErrUnsupported when the adapter cannot guarantee this behavior.
func (d *Disk) MoveNoReplace(ctx context.Context, src, dst string) error {
	return d.noReplace(ctx, src, dst, true)
}

func (d *Disk) noReplace(ctx context.Context, src, dst string, move bool) error {
	op := "copy_no_replace"
	if move {
		op = "move_no_replace"
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := normalizeNonEmptyPath(src)
	if err != nil {
		return newOpError(op, d.name, src, err)
	}
	destination, err := normalizeNonEmptyPath(dst)
	if err != nil {
		return newOpError(op, d.name, dst, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError(op, d.name, destination, ErrReadOnly)
	}
	if move {
		mover, ok := d.adapter.(NoReplaceMover)
		if !ok || !d.adapter.Capabilities().Has(CapabilityMoveNoReplace) {
			return newOpError(op, d.name, destination, ErrUnsupported)
		}
		return newOpError(op, d.name, destination, mover.MoveNoReplace(ctx, source, destination))
	}
	copier, ok := d.adapter.(NoReplaceCopier)
	if !ok || !d.adapter.Capabilities().Has(CapabilityCopyNoReplace) {
		return newOpError(op, d.name, destination, ErrUnsupported)
	}
	return newOpError(op, d.name, destination, copier.CopyNoReplace(ctx, source, destination))
}

func (d *Disk) Stat(ctx context.Context, p string) (FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return FileInfo{}, err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return FileInfo{}, newOpError("stat", d.name, p, err)
	}
	info, err := d.adapter.Stat(ctx, normalized)
	if errors.Is(err, ErrNotFound) {
		if dir, probeErr := d.probePrefix(ctx, normalized, false); probeErr != nil {
			return FileInfo{}, newOpError("stat", d.name, normalized, probeErr)
		} else if dir {
			return FileInfo{Path: normalized, IsDir: true}, nil
		}
	}
	return info, newOpError("stat", d.name, normalized, err)
}

func (d *Disk) Size(ctx context.Context, p string) (int64, error) {
	info, err := d.Stat(ctx, p)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

// Stat 和 Exists 已经检查过对象。复制、移动还需先区分文件和目录标记。
func (d *Disk) probePrefix(ctx context.Context, p string, checkObject bool) (bool, error) {
	provider, ok := d.adapter.(DirectorySemanticsProvider)
	if !ok || provider.DirectorySemantics() != DirectoryPrefixOnly {
		return false, nil
	}
	if checkObject {
		info, err := d.adapter.Stat(ctx, p)
		if !errors.Is(err, ErrNotFound) {
			return info.IsDir, err
		}
	}
	// 服务端可能返回带续页标记的空页。仅完整遍历结束才能确认前缀为空。
	it := pageIterator{disk: d, prefix: p, opts: ListOptions{PageSize: 1}}
	defer it.Close()
	_, err := it.Next(ctx)
	if err == io.EOF {
		return false, nil
	}
	return err == nil, err
}

func (d *Disk) copyPrefixDirectory(ctx context.Context, source string, destination string) error {
	if source == destination {
		return nil
	}
	if isSameOrChildPath(destination, source) {
		return fmt.Errorf("%w: cannot copy a prefix directory into itself", ErrInvalidPath)
	}
	it, err := d.List(ctx, source, WithRecursive(true))
	if err != nil {
		return err
	}
	defer it.Close()
	copied := 0
	rootMarkerCopied := false
	if info, err := d.adapter.Stat(ctx, source); err == nil && info.IsDir {
		if err := d.copyDirectoryMarker(ctx, source, destination); err != nil {
			return err
		}
		copied++
		rootMarkerCopied = true
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	for {
		entry, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			if copied == 0 {
				return ErrNotFound
			}
			return nil
		}
		if err != nil {
			return err
		}
		if entry.Type != EntryFile {
			continue
		}
		if strings.HasSuffix(entry.Path, "/") {
			marker := strings.TrimSuffix(entry.Path, "/")
			if _, err := normalizeNonEmptyPath(marker); err != nil || (marker != source && !strings.HasPrefix(marker, source+"/")) {
				return ErrInvalidPath
			}
			if marker == source && rootMarkerCopied {
				continue
			}
			if err := d.copyDirectoryMarker(ctx, marker, replacePathPrefix(marker, source, destination)); err != nil {
				return err
			}
			copied++
			continue
		}
		target := replacePathPrefix(entry.Path, source, destination)
		if err := d.Copy(ctx, entry.Path, target); err != nil {
			return err
		}
		copied++
	}
}

func (d *Disk) movePrefixDirectory(ctx context.Context, source string, destination string) error {
	if source == destination {
		return nil
	}
	if isSameOrChildPath(destination, source) {
		return fmt.Errorf("%w: cannot move a prefix directory into itself", ErrInvalidPath)
	}
	it, err := d.List(ctx, source, WithRecursive(true))
	if err != nil {
		return err
	}
	defer it.Close()
	var moved []string
	rootMarkerCopied := false
	if info, err := d.adapter.Stat(ctx, source); err == nil && info.IsDir {
		if err := d.copyDirectoryMarker(ctx, source, destination); err != nil {
			return err
		}
		moved = append(moved, source+"/")
		rootMarkerCopied = true
	} else if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	for {
		entry, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			if len(moved) == 0 {
				return ErrNotFound
			}
			if err := d.cleanupMovedPrefixDirectory(ctx, moved); err != nil {
				return &OpError{
					Op:      "move",
					Disk:    d.name,
					Path:    source,
					Partial: true,
					Err:     fmt.Errorf("%w: copy succeeded but deleting source objects failed; source and destination may both exist: %v", ErrPartialFailure, err),
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
		if entry.Type != EntryFile {
			continue
		}
		if strings.HasSuffix(entry.Path, "/") {
			marker := strings.TrimSuffix(entry.Path, "/")
			if _, err := normalizeNonEmptyPath(marker); err != nil || (marker != source && !strings.HasPrefix(marker, source+"/")) {
				return ErrInvalidPath
			}
			if marker == source && rootMarkerCopied {
				continue
			}
			if err := d.copyDirectoryMarker(ctx, marker, replacePathPrefix(marker, source, destination)); err != nil {
				return err
			}
			moved = append(moved, entry.Path)
			continue
		}
		target := replacePathPrefix(entry.Path, source, destination)
		if err := d.Copy(ctx, entry.Path, target); err != nil {
			return err
		}
		moved = append(moved, entry.Path)
	}
}

func (d *Disk) copyDirectoryMarker(ctx context.Context, source string, destination string) error {
	if copier, ok := d.adapter.(Copier); ok && d.adapter.Capabilities().Has(CapabilityCopy) {
		return copier.Copy(ctx, source+"/", destination+"/")
	}
	reader, err := d.adapter.Open(ctx, source+"/")
	if err != nil {
		return err
	}
	writeErr := d.adapter.Write(ctx, destination+"/", reader, DefaultWriteOptions())
	return errors.Join(writeErr, reader.Close())
}

func (d *Disk) cleanupMovedPrefixDirectory(ctx context.Context, paths []string) error {
	var multi MultiError
	multi.Op = "move cleanup"
	for _, p := range paths {
		if err := d.adapter.Delete(ctx, p); err != nil {
			multi.Errors = append(multi.Errors, PathError{Path: p, Err: err})
		}
	}
	if len(multi.Errors) == 0 {
		return nil
	}
	return &multi
}

func replacePathPrefix(p string, source string, destination string) string {
	if p == source {
		return destination
	}
	return destination + strings.TrimPrefix(p, source)
}

func isSameOrChildPath(path string, parent string) bool {
	return path == parent || strings.HasPrefix(path, parent+"/")
}

func (d *Disk) LastModified(ctx context.Context, p string) (time.Time, error) {
	info, err := d.Stat(ctx, p)
	if err != nil {
		return time.Time{}, err
	}
	return info.LastModified, nil
}

func (d *Disk) MimeType(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return "", newOpError("mime type", d.name, p, err)
	}
	if detector, ok := d.adapter.(interface {
		MimeType(context.Context, string) (string, error)
	}); ok {
		mime, err := detector.MimeType(ctx, normalized)
		return mime, newOpError("mime type", d.name, normalized, err)
	}
	rc, err := d.adapter.Open(ctx, normalized)
	if err != nil {
		return "", newOpError("mime type", d.name, normalized, err)
	}
	defer rc.Close()
	var buf [512]byte
	n, readErr := io.ReadFull(rc, buf[:])
	if readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) && !errors.Is(readErr, io.EOF) {
		return "", newOpError("mime type", d.name, normalized, readErr)
	}
	return http.DetectContentType(buf[:n]), nil
}

func (d *Disk) Files(ctx context.Context, dir string) ([]string, error) {
	it, err := d.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	return collectIterator(ctx, it, EntryFile)
}

func (d *Disk) AllFiles(ctx context.Context, dir string) ([]string, error) {
	it, err := d.List(ctx, dir, WithRecursive(true))
	if err != nil {
		return nil, err
	}
	return collectIterator(ctx, it, EntryFile)
}

func (d *Disk) Directories(ctx context.Context, dir string) ([]string, error) {
	it, err := d.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	return collectIterator(ctx, it, EntryDirectory)
}

func (d *Disk) AllDirectories(ctx context.Context, dir string) ([]string, error) {
	it, err := d.List(ctx, dir, WithRecursive(true))
	if err != nil {
		return nil, err
	}
	return collectIterator(ctx, it, EntryDirectory)
}

func (d *Disk) MakeDirectory(ctx context.Context, dir string, opts ...DirectoryOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(dir)
	if err != nil {
		return newOpError("make directory", d.name, dir, err)
	}
	options, err := applyDirectoryOptions(opts)
	if err != nil {
		return newOpError("make directory", d.name, normalized, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError("make directory", d.name, normalized, ErrReadOnly)
	}
	if d.adapter.Capabilities().Has(CapabilityDirectory) {
		manager, ok := d.adapter.(DirectoryManager)
		if !ok {
			return newOpError("make directory", d.name, normalized, ErrUnsupported)
		}
		return newOpError("make directory", d.name, normalized, manager.MakeDirectory(ctx, normalized, options))
	}
	if provider, ok := d.adapter.(DirectorySemanticsProvider); ok && provider.DirectorySemantics() == DirectoryPrefixOnly {
		return nil
	}
	return newOpError("make directory", d.name, normalized, ErrUnsupported)
}

// DeleteEmptyDirectory removes a directory only if the adapter supports an
// atomic non-recursive directory removal.
func (d *Disk) DeleteEmptyDirectory(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(dir)
	if err != nil {
		return newOpError("delete empty directory", d.name, dir, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError("delete empty directory", d.name, normalized, ErrReadOnly)
	}
	if provider, ok := d.adapter.(DirectorySemanticsProvider); ok && provider.DirectorySemantics() == DirectoryPrefixOnly {
		return newOpError("delete empty directory", d.name, normalized, ErrUnsupported)
	}
	deleter, ok := d.adapter.(EmptyDirectoryDeleter)
	if !ok {
		return newOpError("delete empty directory", d.name, normalized, ErrUnsupported)
	}
	return newOpError("delete empty directory", d.name, normalized, deleter.DeleteEmptyDirectory(ctx, normalized))
}

func (d *Disk) DeleteDirectory(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(dir)
	if err != nil {
		return newOpError("delete directory", d.name, dir, err)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError("delete directory", d.name, normalized, ErrReadOnly)
	}
	if d.adapter.Capabilities().Has(CapabilityDirectory) {
		manager, ok := d.adapter.(DirectoryManager)
		if !ok {
			return newOpError("delete directory", d.name, normalized, ErrUnsupported)
		}
		return newOpError("delete directory", d.name, normalized, manager.DeleteDirectory(ctx, normalized))
	}
	provider, ok := d.adapter.(DirectorySemanticsProvider)
	if !ok || provider.DirectorySemantics() != DirectoryPrefixOnly {
		return newOpError("delete directory", d.name, normalized, ErrUnsupported)
	}
	it, err := d.List(ctx, normalized, WithRecursive(true))
	if err != nil {
		return err
	}
	defer it.Close()
	batch := make([]string, 0, deleteDirectoryBatchSize)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := d.DeleteMany(ctx, batch, WithIgnoreMissing())
		batch = batch[:0]
		return err
	}
	for {
		entry, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			if err := flush(); err != nil {
				return err
			}
			// Some S3-compatible servers store a directory as an object ending in '/'.
			// Listings can omit the marker for the directory being listed.
			if deleter, ok := d.adapter.(DirectoryMarkerDeleter); ok {
				if err := deleter.DeleteDirectoryMarker(ctx, normalized); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrUnsupported) {
					return newOpError("delete directory marker", d.name, normalized, err)
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
		if entry.Type == EntryFile {
			if strings.HasSuffix(entry.Path, "/") {
				marker := strings.TrimSuffix(entry.Path, "/")
				if _, err := normalizeNonEmptyPath(marker); err != nil || (marker != normalized && !strings.HasPrefix(marker, normalized+"/")) {
					return newOpError("delete directory marker", d.name, entry.Path, ErrInvalidPath)
				}
				var err error
				deleter, ok := d.adapter.(DirectoryMarkerDeleter)
				if ok {
					err = deleter.DeleteDirectoryMarker(ctx, marker)
				}
				if !ok || errors.Is(err, ErrUnsupported) {
					err = d.adapter.Delete(ctx, entry.Path)
				}
				if err != nil && !errors.Is(err, ErrNotFound) {
					return newOpError("delete directory marker", d.name, entry.Path, err)
				}
				continue
			}
			batch = append(batch, entry.Path)
			if len(batch) >= deleteDirectoryBatchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
}

func (d *Disk) List(ctx context.Context, prefix string, opts ...ListOption) (EntryIterator, error) {
	options := applyListOptions(opts)
	normalized, err := NormalizePath(prefix)
	if err != nil {
		return nil, newOpError("list", d.name, prefix, err)
	}
	return &pageIterator{disk: d, prefix: normalized, opts: options}, nil
}

func (d *Disk) ListPage(ctx context.Context, prefix string, opts ...ListOption) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	normalized, err := NormalizePath(prefix)
	if err != nil {
		return Page{}, newOpError("list page", d.name, prefix, err)
	}
	options := applyListOptions(opts)
	page, err := d.adapter.ListPage(ctx, normalized, options)
	return page, newOpError("list page", d.name, normalized, err)
}

func (d *Disk) URL(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return "", newOpError("url", d.name, p, err)
	}
	if !d.adapter.Capabilities().Has(CapabilityURL) {
		return "", newOpError("url", d.name, normalized, ErrUnsupported)
	}
	generator, ok := d.adapter.(URLGenerator)
	if !ok {
		return "", newOpError("url", d.name, normalized, ErrUnsupported)
	}
	url, err := generator.URL(ctx, normalized)
	return url, newOpError("url", d.name, normalized, err)
}

func (d *Disk) TemporaryURL(ctx context.Context, p string, expiresAt time.Time, opts ...URLOption) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return "", newOpError("temporary url", d.name, p, err)
	}
	if !expiresAt.After(time.Now()) {
		return "", newOpError("temporary url", d.name, normalized, ErrInvalidExpiration)
	}
	if !d.adapter.Capabilities().Has(CapabilityTemporaryURL) {
		return "", newOpError("temporary url", d.name, normalized, ErrUnsupported)
	}
	generator, ok := d.adapter.(TemporaryURLGenerator)
	if !ok {
		return "", newOpError("temporary url", d.name, normalized, ErrUnsupported)
	}
	url, err := generator.TemporaryURL(ctx, normalized, expiresAt, applyURLOptions(opts))
	return url, newOpError("temporary url", d.name, normalized, err)
}

func (d *Disk) GetVisibility(ctx context.Context, p string) (Visibility, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return "", newOpError("get visibility", d.name, p, err)
	}
	if !d.adapter.Capabilities().Has(CapabilityVisibility) {
		return "", newOpError("get visibility", d.name, normalized, ErrUnsupported)
	}
	controller, ok := d.adapter.(VisibilityController)
	if !ok {
		return "", newOpError("get visibility", d.name, normalized, ErrUnsupported)
	}
	visibility, err := controller.GetVisibility(ctx, normalized)
	return visibility, newOpError("get visibility", d.name, normalized, err)
}

func (d *Disk) SetVisibility(ctx context.Context, p string, visibility Visibility) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	normalized, err := normalizeNonEmptyPath(p)
	if err != nil {
		return newOpError("set visibility", d.name, p, err)
	}
	if !visibility.Valid() || visibility == "" {
		return newOpError("set visibility", d.name, normalized, ErrInvalidVisibility)
	}
	if isReadOnlyAdapter(d.adapter) {
		return newOpError("set visibility", d.name, normalized, ErrReadOnly)
	}
	if !d.adapter.Capabilities().Has(CapabilityVisibility) {
		return newOpError("set visibility", d.name, normalized, ErrUnsupported)
	}
	controller, ok := d.adapter.(VisibilityController)
	if !ok {
		return newOpError("set visibility", d.name, normalized, ErrUnsupported)
	}
	return newOpError("set visibility", d.name, normalized, controller.SetVisibility(ctx, normalized, visibility))
}
