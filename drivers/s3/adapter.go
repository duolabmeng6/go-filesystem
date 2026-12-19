package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/objectlist"
	"github.com/duolabmeng6/go-filesystem/internal/objectread"
	"github.com/duolabmeng6/go-filesystem/internal/uploadbody"
)

type Adapter struct {
	client       Client
	presigner    PresignClient
	bucket       string
	baseURL      string
	urlEnabled   bool
	visibility   filesystem.Visibility
	disableACL   bool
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
	visibility := a.visibility
	if opts.Visibility != "" {
		visibility = opts.Visibility
	}
	if a.disableACL && opts.Visibility != "" {
		return filesystem.ErrUnsupported
	}
	if !opts.Overwrite {
		if err := a.checkTargetAbsent(ctx, path); err != nil {
			return err
		}
	}
	body, contentLength, cleanup, err := preparePutObjectBody(ctx, r)
	if err != nil {
		return err
	}
	defer cleanup()
	input := &awss3.PutObjectInput{
		Bucket:        &a.bucket,
		Key:           &path,
		Body:          body,
		ContentLength: &contentLength,
	}
	if !opts.Overwrite {
		input.IfNoneMatch = stringPtr("*")
	}
	if !a.disableACL {
		if acl := objectACL(visibility); acl != "" {
			input.ACL = acl
		}
	}
	_, err = a.client.PutObject(ctx, input)
	return mapWriteError(err, opts.Overwrite)
}

func preparePutObjectBody(ctx context.Context, r io.Reader) (io.Reader, int64, func(), error) {
	if seeker, ok := r.(io.ReadSeeker); ok {
		current, err := seeker.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil, 0, nil, err
		}
		end, err := seeker.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, 0, nil, err
		}
		if _, err := seeker.Seek(current, io.SeekStart); err != nil {
			return nil, 0, nil, err
		}
		return seeker, end - current, func() {}, nil
	}
	if buf, ok := r.(*bytes.Buffer); ok {
		data := buf.Next(buf.Len())
		return bytes.NewReader(data), int64(len(data)), func() {}, nil
	}
	return uploadbody.Spool(ctx, r, "go-filesystem-s3-put-*")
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
	output, err := a.client.GetObject(ctx, &awss3.GetObjectInput{Bucket: &a.bucket, Key: &path, Range: header}, func(options *awss3.Options) {
		options.APIOptions = append(options.APIOptions, awsmiddleware.AddRawResponseToMetadata)
	})
	if err != nil {
		if output != nil && output.Body != nil {
			_ = output.Body.Close()
		}
		return filesystem.RangeResponse{}, filesystem.FileInfo{}, mapError(err)
	}
	if output == nil {
		return filesystem.RangeResponse{}, filesystem.FileInfo{}, fmt.Errorf("s3: empty GetObject response")
	}
	status := 0
	if response, ok := awsmiddleware.GetRawResponse(output.ResultMetadata).(*smithyhttp.Response); ok && response != nil && response.Response != nil {
		status = response.StatusCode
	}
	stream, err := objectread.Response("s3", output.Body, status, output.ContentRange, objectread.Type(output.ContentType), aws.ToInt64(output.ContentLength), requested)
	if err != nil || requested != nil {
		return stream, filesystem.FileInfo{}, err
	}
	size := int64(-1)
	if output.ContentLength != nil {
		size = *output.ContentLength
	}
	return stream, objectread.Info(path, size, output.LastModified, false), nil
}

func (a *Adapter) Delete(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := a.head(ctx, path); err != nil {
		return err
	}
	_, err := a.client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: &a.bucket, Key: &path})
	return mapError(err)
}

func (a *Adapter) DeleteDirectoryMarker(ctx context.Context, dir string) error {
	_, err := a.client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: &a.bucket, Key: stringPtr(dir + "/")})
	return mapError(err)
}

func (a *Adapter) checkTargetAbsent(ctx context.Context, path string) error {
	exists, err := a.Exists(ctx, path)
	if exists {
		return filesystem.ErrAlreadyExists
	}
	return err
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

func (a *Adapter) Stat(ctx context.Context, path string) (filesystem.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.FileInfo{}, err
	}
	output, err := a.head(ctx, path)
	isDir := false
	if errors.Is(err, filesystem.ErrNotFound) {
		output, err = a.head(ctx, path+"/")
		isDir = err == nil
	}
	if err != nil {
		return filesystem.FileInfo{}, err
	}
	return objectread.Info(path, aws.ToInt64(output.ContentLength), output.LastModified, isDir), nil
}

func (a *Adapter) ListPage(ctx context.Context, prefix string, opts filesystem.ListOptions) (filesystem.Page, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.Page{}, err
	}
	listPrefix, pageSize := objectlist.Parameters(prefix, opts.PageSize)
	input := &awss3.ListObjectsV2Input{
		Bucket:            &a.bucket,
		Prefix:            &listPrefix,
		MaxKeys:           int32Ptr(int32(pageSize)),
		ContinuationToken: stringPtrIfNotEmpty(opts.Cursor),
		StartAfter:        objectlist.StartAfter(ctx, listPrefix),
	}
	if !opts.Recursive {
		input.Delimiter = stringPtr("/")
	}
	output, err := a.client.ListObjectsV2(ctx, input)
	if err != nil {
		return filesystem.Page{}, mapError(err)
	}
	page := objectlist.NewPage(listPrefix, len(output.Contents)+len(output.CommonPrefixes))
	for _, object := range output.Contents {
		page.File(awsString(object.Key), aws.ToInt64(object.Size), object.LastModified)
	}
	for _, prefix := range output.CommonPrefixes {
		page.Directory(awsString(prefix.Prefix))
	}
	return page.Finish(awsString(output.NextContinuationToken)), nil
}

func (a *Adapter) Capabilities() filesystem.CapabilitySet {
	return a.capabilities.Clone()
}

func (a *Adapter) Copy(ctx context.Context, src string, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	copySource := a.bucket + "/" + escapePath(src)
	input := &awss3.CopyObjectInput{
		Bucket:     &a.bucket,
		Key:        &dst,
		CopySource: &copySource,
	}
	if !a.disableACL {
		if acl := objectACL(a.visibility); acl != "" {
			input.ACL = acl
		}
	}
	_, err := a.client.CopyObject(ctx, input)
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
	request := &awss3.GetObjectInput{
		Bucket: &a.bucket,
		Key:    &path,
	}
	applyS3URLParameters(request, opts.Parameters)
	output, err := a.presigner.PresignGetObject(ctx, request, awss3.WithPresignExpires(time.Until(expiresAt)))
	if err != nil {
		return "", mapError(err)
	}
	return output.URL, nil
}

func applyS3URLParameters(request *awss3.GetObjectInput, parameters map[string]string) {
	if request == nil {
		return
	}
	for key, value := range parameters {
		switch strings.ToLower(key) {
		case "response-cache-control":
			request.ResponseCacheControl = stringPtr(value)
		case "response-content-disposition":
			request.ResponseContentDisposition = stringPtr(value)
		case "response-content-encoding":
			request.ResponseContentEncoding = stringPtr(value)
		case "response-content-language":
			request.ResponseContentLanguage = stringPtr(value)
		case "response-content-type":
			request.ResponseContentType = stringPtr(value)
		case "response-expires":
			if parsed, err := http.ParseTime(value); err == nil {
				request.ResponseExpires = &parsed
			}
		}
	}
}

func (a *Adapter) GetVisibility(ctx context.Context, path string) (filesystem.Visibility, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if a.disableACL {
		return "", filesystem.ErrUnsupported
	}
	output, err := a.client.GetObjectAcl(ctx, &awss3.GetObjectAclInput{Bucket: &a.bucket, Key: &path})
	if err != nil {
		return "", mapError(err)
	}
	for _, grant := range output.Grants {
		if grant.Permission == types.PermissionRead && grant.Grantee != nil && grant.Grantee.Type == types.TypeGroup && grant.Grantee.URI != nil && strings.Contains(*grant.Grantee.URI, "AllUsers") {
			return filesystem.VisibilityPublic, nil
		}
	}
	return filesystem.VisibilityPrivate, nil
}

func (a *Adapter) SetVisibility(ctx context.Context, path string, visibility filesystem.Visibility) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if visibility == "" || !visibility.Valid() {
		return filesystem.ErrInvalidVisibility
	}
	if a.disableACL {
		return filesystem.ErrUnsupported
	}
	_, err := a.client.PutObjectAcl(ctx, &awss3.PutObjectAclInput{
		Bucket: &a.bucket,
		Key:    &path,
		ACL:    objectACL(visibility),
	})
	return mapError(err)
}

func (a *Adapter) MimeType(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	output, err := a.head(ctx, path)
	if err != nil {
		return "", err
	}
	return objectread.Type(output.ContentType), nil
}

func (a *Adapter) head(ctx context.Context, path string) (*awss3.HeadObjectOutput, error) {
	output, err := a.client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: &a.bucket, Key: &path})
	if err != nil {
		return nil, mapError(err)
	}
	return output, nil
}

// ConditionalWriteError 表示服务端拒绝带防覆盖条件的请求。调用方不能据此自动改为覆盖写入。
type ConditionalWriteError struct{ cause error }

func (e *ConditionalWriteError) Error() string { return "s3: conditional write rejected by provider" }
func (e *ConditionalWriteError) Unwrap() error { return e.cause }

func mapWriteError(err error, overwrite bool) error {
	var apiErr smithy.APIError
	if !overwrite && errors.As(err, &apiErr) && apiErr.ErrorCode() == "NotImplemented" {
		return &ConditionalWriteError{cause: err}
	}
	return mapError(err)
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchKey", "NoSuchUpload", "NotFound", "NoSuchBucket", "404":
			return fmt.Errorf("%w: %s", filesystem.ErrNotFound, apiErr.ErrorCode())
		case "PreconditionFailed", "ObjectAlreadyExists", "412":
			return fmt.Errorf("%w: %s", filesystem.ErrAlreadyExists, apiErr.ErrorCode())
		}
	}
	var responseErr *awshttp.ResponseError
	if errors.As(err, &responseErr) {
		switch responseErr.HTTPStatusCode() {
		case http.StatusNotFound:
			return filesystem.ErrNotFound
		case http.StatusPreconditionFailed:
			return filesystem.ErrAlreadyExists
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

func stringPtr(value string) *string { return &value }

func stringPtrIfNotEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func int32Ptr(value int32) *int32 { return &value }

func awsString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// MatchesWriteACL 只接受拥有者独占完全控制权的标准私有 ACL。
// 不把其他用户的授权、非标准响应或被禁用的 ACL 视为已匹配。
func (a *Adapter) MatchesWriteACL(ctx context.Context, path string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if a.disableACL || a.visibility == filesystem.VisibilityPublic {
		return false, filesystem.ErrUnsupported
	}
	out, err := a.client.GetObjectAcl(ctx, &awss3.GetObjectAclInput{Bucket: &a.bucket, Key: &path})
	if err != nil {
		return false, mapError(err)
	}
	if out == nil || out.Owner == nil || aws.ToString(out.Owner.ID) == "" || len(out.Grants) != 1 {
		return false, nil
	}
	grant := out.Grants[0]
	g := grant.Grantee
	return grant.Permission == types.PermissionFullControl && g != nil && g.Type == types.TypeCanonicalUser &&
		aws.ToString(g.ID) == *out.Owner.ID && g.URI == nil && g.EmailAddress == nil, nil
}
