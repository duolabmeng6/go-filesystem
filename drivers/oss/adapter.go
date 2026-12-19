package oss

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	aliyunoss "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/objectlist"
	"github.com/duolabmeng6/go-filesystem/internal/objectread"
)

const deleteObjectsBatchSize = 1000

type Adapter struct {
	client       Client
	bucket       string
	baseURL      string
	urlEnabled   bool
	visibility   filesystem.Visibility
	capabilities filesystem.CapabilitySet
}

func (a *Adapter) Write(ctx context.Context, path string, r io.Reader, opts filesystem.WriteOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil {
		return fmt.Errorf("%w: nil reader", filesystem.ErrInvalidPath)
	}
	if !opts.Visibility.Valid() {
		return filesystem.ErrInvalidVisibility
	}
	if !opts.Overwrite {
		if err := a.checkTargetAbsent(ctx, path); err != nil {
			return err
		}
	}
	request := &aliyunoss.PutObjectRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
		Body:   r,
	}
	if !opts.Overwrite {
		request.ForbidOverwrite = aliyunoss.Ptr("true")
	}
	visibility := a.visibility
	if opts.Visibility != "" {
		visibility = opts.Visibility
	}
	request.Acl = objectACL(visibility)
	_, err := a.client.PutObject(ctx, request)
	return mapError(err)
}

func (a *Adapter) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	body, _, err := a.OpenWithContentType(ctx, path)
	return body, err
}

// OpenWithContentType 返回同一次 GetObject 的原始流和对象类型。
func (a *Adapter) OpenWithContentType(ctx context.Context, path string) (io.ReadCloser, string, error) {
	result, _, err := a.OpenWithInfo(ctx, path)
	return result.Body, result.ContentType, err
}

// OpenWithInfo 从同一次 GetObject 取得完整流和文件元数据。
func (a *Adapter) OpenWithInfo(ctx context.Context, path string) (filesystem.RangeResponse, filesystem.FileInfo, error) {
	return a.getObject(ctx, path, nil)
}

// OpenRange 读取单个字节范围，校验服务端实际返回的区间。
func (a *Adapter) OpenRange(ctx context.Context, path string, r filesystem.ByteRange) (filesystem.RangeResponse, error) {
	stream, _, err := a.getObject(ctx, path, &r)
	return stream, err
}

func (a *Adapter) getObject(ctx context.Context, path string, requested *filesystem.ByteRange) (filesystem.RangeResponse, filesystem.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.RangeResponse{}, filesystem.FileInfo{}, err
	}
	var header *string
	if requested != nil {
		value, err := requested.Header()
		if err != nil {
			return filesystem.RangeResponse{}, filesystem.FileInfo{}, err
		}
		header = &value
	}
	result, err := a.client.GetObject(ctx, &aliyunoss.GetObjectRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
		Range:  header,
		// 禁用传输层自动 gzip，保留对象字节和原始 Content-Length。
		RequestCommon: aliyunoss.RequestCommon{Headers: map[string]string{"Accept-Encoding": "identity"}},
	})
	if err != nil {
		if result != nil && result.Body != nil {
			_ = result.Body.Close()
		}
		return filesystem.RangeResponse{}, filesystem.FileInfo{}, mapError(err)
	}
	if result == nil {
		return filesystem.RangeResponse{}, filesystem.FileInfo{}, fmt.Errorf("oss: empty GetObject response")
	}
	stream, err := objectread.Response("oss", result.Body, result.StatusCode, result.ContentRange, objectread.Type(result.ContentType), result.ContentLength, requested)
	if err != nil || requested != nil {
		return stream, filesystem.FileInfo{}, err
	}
	size := result.ContentLength
	if size == 0 && result.Headers.Get("Content-Length") == "" {
		size = -1
	}
	return stream, objectread.Info(path, size, result.LastModified, false), nil
}

func (a *Adapter) Delete(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := a.head(ctx, path); err != nil {
		return err
	}
	_, err := a.client.DeleteObject(ctx, &aliyunoss.DeleteObjectRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
	})
	return mapError(err)
}

func (a *Adapter) DeleteDirectoryMarker(ctx context.Context, dir string) error {
	_, err := a.client.DeleteObject(ctx, &aliyunoss.DeleteObjectRequest{Bucket: aliyunoss.Ptr(a.bucket), Key: aliyunoss.Ptr(dir + "/")})
	return mapError(err)
}

func (a *Adapter) DeleteMany(ctx context.Context, paths []string, opts filesystem.DeleteOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	if !opts.IgnoreMissing {
		var multi filesystem.MultiError
		multi.Op = "delete many"
		for _, path := range paths {
			err := a.Delete(ctx, path)
			if err != nil {
				multi.Errors = append(multi.Errors, filesystem.PathError{Path: path, Err: err})
			}
		}
		if len(multi.Errors) > 0 {
			return &multi
		}
		return nil
	}
	for start := 0; start < len(paths); start += deleteObjectsBatchSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		end := start + deleteObjectsBatchSize
		if end > len(paths) {
			end = len(paths)
		}
		objects := make([]aliyunoss.ObjectIdentifier, 0, end-start)
		for _, path := range paths[start:end] {
			objects = append(objects, aliyunoss.ObjectIdentifier{Key: aliyunoss.Ptr(path)})
		}
		_, err := a.client.DeleteMultipleObjects(ctx, &aliyunoss.DeleteMultipleObjectsRequest{
			Bucket: aliyunoss.Ptr(a.bucket),
			Delete: &aliyunoss.Delete{
				Objects: objects,
				Quiet:   true,
			},
		})
		if err != nil {
			return mapError(err)
		}
	}
	return nil
}

func (a *Adapter) Exists(ctx context.Context, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, err := a.Stat(ctx, path)
	if errors.Is(err, filesystem.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (a *Adapter) checkTargetAbsent(ctx context.Context, path string) error {
	exists, err := a.Exists(ctx, path)
	if err != nil {
		return err
	}
	if exists {
		return filesystem.ErrAlreadyExists
	}
	return nil
}

func (a *Adapter) Stat(ctx context.Context, path string) (filesystem.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.FileInfo{}, err
	}
	result, err := a.head(ctx, path)
	isDir := false
	if errors.Is(err, filesystem.ErrNotFound) {
		result, err = a.head(ctx, path+"/")
		isDir = err == nil
	}
	if err != nil {
		return filesystem.FileInfo{}, err
	}
	return objectread.Info(path, result.ContentLength, result.LastModified, isDir), nil
}

func (a *Adapter) ListPage(ctx context.Context, prefix string, opts filesystem.ListOptions) (filesystem.Page, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.Page{}, err
	}
	listPrefix, pageSize := objectlist.Parameters(prefix, opts.PageSize)
	request := &aliyunoss.ListObjectsV2Request{
		Bucket:            aliyunoss.Ptr(a.bucket),
		Prefix:            aliyunoss.Ptr(listPrefix),
		MaxKeys:           int32(pageSize),
		ContinuationToken: stringPtrIfNotEmpty(opts.Cursor),
		StartAfter:        objectlist.StartAfter(ctx, listPrefix),
	}
	if !opts.Recursive {
		request.Delimiter = aliyunoss.Ptr("/")
	}
	var options []func(*aliyunoss.Options)
	if request.StartAfter != nil {
		// Bound speculative work even when the service retries unsupported requests.
		options = append(options, func(o *aliyunoss.Options) { o.RetryMaxAttempts = aliyunoss.Ptr(1) })
	}
	result, err := a.client.ListObjectsV2(ctx, request, options...)
	if err != nil {
		var serviceErr *aliyunoss.ServiceError
		if request.StartAfter != nil && errors.As(err, &serviceErr) && objectlist.UnsupportedStartAfter(serviceErr.StatusCode) {
			return filesystem.Page{}, objectlist.ErrStartAfterUnsupported
		}
		return filesystem.Page{}, mapError(err)
	}
	page := objectlist.NewPage(listPrefix, len(result.Contents)+len(result.CommonPrefixes))
	for _, object := range result.Contents {
		page.File(aliyunoss.ToString(object.Key), object.Size, object.LastModified)
	}
	for _, prefix := range result.CommonPrefixes {
		page.Directory(aliyunoss.ToString(prefix.Prefix))
	}
	return page.Finish(aliyunoss.ToString(result.NextContinuationToken)), nil
}

func (a *Adapter) Capabilities() filesystem.CapabilitySet {
	return a.capabilities.Clone()
}

func (a *Adapter) Copy(ctx context.Context, src string, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := a.client.CopyObject(ctx, &aliyunoss.CopyObjectRequest{
		Bucket:       aliyunoss.Ptr(a.bucket),
		Key:          aliyunoss.Ptr(dst),
		SourceBucket: aliyunoss.Ptr(a.bucket),
		SourceKey:    aliyunoss.Ptr(src),
		Acl:          objectACL(a.visibility),
	})
	return mapError(err)
}

func (a *Adapter) DirectorySemantics() filesystem.DirectorySemantics {
	return filesystem.DirectoryPrefixOnly
}

func (a *Adapter) URL(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !a.urlEnabled {
		return "", filesystem.ErrUnsupported
	}
	return a.baseURL + "/" + escapePath(path), nil
}

func (a *Adapter) TemporaryURL(ctx context.Context, path string, expiresAt time.Time, opts filesystem.URLOptions) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	request := &aliyunoss.GetObjectRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
	}
	applyOSSURLParameters(request, opts.Parameters)
	result, err := a.client.Presign(ctx, request, aliyunoss.PresignExpiration(expiresAt))
	if err != nil {
		return "", mapError(err)
	}
	return result.URL, nil
}

func applyOSSURLParameters(request *aliyunoss.GetObjectRequest, parameters map[string]string) {
	if request == nil {
		return
	}
	for key, value := range parameters {
		switch strings.ToLower(key) {
		case "response-cache-control":
			request.ResponseCacheControl = aliyunoss.Ptr(value)
		case "response-content-disposition":
			request.ResponseContentDisposition = aliyunoss.Ptr(value)
		case "response-content-encoding":
			request.ResponseContentEncoding = aliyunoss.Ptr(value)
		case "response-content-language":
			request.ResponseContentLanguage = aliyunoss.Ptr(value)
		case "response-content-type":
			request.ResponseContentType = aliyunoss.Ptr(value)
		case "response-expires":
			request.ResponseExpires = aliyunoss.Ptr(value)
		case "x-oss-process":
			request.Process = aliyunoss.Ptr(value)
		}
	}
}

func (a *Adapter) GetVisibility(ctx context.Context, path string) (filesystem.Visibility, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	result, err := a.client.GetObjectAcl(ctx, &aliyunoss.GetObjectAclRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
	})
	if err != nil {
		return "", mapError(err)
	}
	switch aliyunoss.ToString(result.ACL) {
	case string(aliyunoss.ObjectACLPublicRead), string(aliyunoss.ObjectACLPublicReadWrite):
		return filesystem.VisibilityPublic, nil
	case string(aliyunoss.ObjectACLPrivate):
		return filesystem.VisibilityPrivate, nil
	case "", string(aliyunoss.ObjectACLDefault):
		return filesystem.VisibilityDefault, nil
	default:
		return "", filesystem.ErrUnsupported
	}
}

func (a *Adapter) SetVisibility(ctx context.Context, path string, visibility filesystem.Visibility) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if visibility == "" || !visibility.Valid() {
		return filesystem.ErrInvalidVisibility
	}
	_, err := a.client.PutObjectAcl(ctx, &aliyunoss.PutObjectAclRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
		Acl:    objectACL(visibility),
	})
	return mapError(err)
}

func (a *Adapter) MimeType(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	result, err := a.head(ctx, path)
	if err != nil {
		return "", err
	}
	return objectread.Type(result.ContentType), nil
}

func (a *Adapter) head(ctx context.Context, path string) (*aliyunoss.HeadObjectResult, error) {
	result, err := a.client.HeadObject(ctx, &aliyunoss.HeadObjectRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
	})
	if err != nil {
		return nil, mapError(err)
	}
	return result, nil
}

func objectACL(visibility filesystem.Visibility) aliyunoss.ObjectACLType {
	if visibility == filesystem.VisibilityPublic {
		return aliyunoss.ObjectACLPublicRead
	}
	if visibility == filesystem.VisibilityDefault {
		return aliyunoss.ObjectACLDefault
	}
	return aliyunoss.ObjectACLPrivate
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var serviceErr *aliyunoss.ServiceError
	if errors.As(err, &serviceErr) {
		switch serviceErr.StatusCode {
		case http.StatusNotFound:
			return fmt.Errorf("%w: %s", filesystem.ErrNotFound, serviceErr.Code)
		case http.StatusPreconditionFailed:
			return fmt.Errorf("%w: %s", filesystem.ErrAlreadyExists, serviceErr.Code)
		}
		switch serviceErr.Code {
		case "NoSuchKey", "NoSuchUpload", "NoSuchBucket", "NotFound":
			return fmt.Errorf("%w: %s", filesystem.ErrNotFound, serviceErr.Code)
		case "FileAlreadyExists", "ObjectAlreadyExists":
			return fmt.Errorf("%w: %s", filesystem.ErrAlreadyExists, serviceErr.Code)
		}
	}
	return err
}

func trimBaseURL(baseURL string) string {
	return strings.TrimRight(baseURL, "/")
}

func escapePath(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func stringPtrIfNotEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return aliyunoss.Ptr(value)
}

// MatchesWriteACL 严格匹配写入时的对象权限。省略的权限字段无法证明对象继承桶权限。
func (a *Adapter) MatchesWriteACL(ctx context.Context, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	out, err := a.client.GetObjectAcl(ctx, &aliyunoss.GetObjectAclRequest{Bucket: &a.bucket, Key: &path})
	if err != nil {
		return false, mapError(err)
	}
	return out != nil && aliyunoss.ToString(out.ACL) == string(objectACL(a.visibility)), nil
}
