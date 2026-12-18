package s3

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/duolabmeng6/go-filesystem"
)

// 可选接口，已有自定义 Client 无需新增方法。
type deleteObjectsClient interface {
	DeleteObjects(context.Context, *awss3.DeleteObjectsInput, ...func(*awss3.Options)) (*awss3.DeleteObjectsOutput, error)
}

// DeleteMany 仅在允许忽略不存在的对象时使用 S3 批量删除。
// 严格删除仍需逐个检查对象是否存在。
func (a *Adapter) DeleteMany(ctx context.Context, paths []string, opts filesystem.DeleteOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}
	client, ok := a.client.(deleteObjectsClient)
	if !ok || !opts.IgnoreMissing {
		return filesystem.ErrUnsupported
	}
	// 版本化存储桶中重复删除会增加额外的删除标记。
	seen := make(map[string]struct{}, len(paths))
	objects := make([]types.ObjectIdentifier, 0, len(paths))
	for _, key := range paths {
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		objects = append(objects, types.ObjectIdentifier{Key: aws.String(key)})
	}
	const maxDeleteObjects = 1000
	multi := &filesystem.MultiError{Op: "delete many"}
	for batch := range slices.Chunk(objects, maxDeleteObjects) {
		if err := ctx.Err(); err != nil {
			return err
		}
		out, err := client.DeleteObjects(ctx, &awss3.DeleteObjectsInput{Bucket: &a.bucket, Delete: &types.Delete{Objects: batch}})
		if err != nil {
			// 请求发出后不能向 Disk 返回 ErrUnsupported 触发逐项重放。
			if errors.Is(err, filesystem.ErrUnsupported) {
				return fmt.Errorf("s3: DeleteObjects failed: %v", err)
			}
			return mapError(err)
		}
		if err := checkDeleteResult(batch, out, multi); err != nil {
			return err
		}
	}
	if len(multi.Errors) > 0 {
		return multi
	}
	return nil
}

// 非静默响应必须逐一确认每个键，避免将截断或重复回执判为成功。
func checkDeleteResult(batch []types.ObjectIdentifier, out *awss3.DeleteObjectsOutput, multi *filesystem.MultiError) error {
	if out == nil || len(out.Deleted)+len(out.Errors) != len(batch) {
		return errors.New("s3: incomplete DeleteObjects result")
	}
	pending := make(map[string]bool, len(batch))
	for _, obj := range batch {
		pending[*obj.Key] = true
	}
	claim := func(key *string) bool {
		if key == nil || !pending[*key] {
			return false
		}
		delete(pending, *key)
		return true
	}
	for _, entry := range out.Deleted {
		if !claim(entry.Key) {
			return errors.New("s3: invalid DeleteObjects success key")
		}
	}
	for _, failure := range out.Errors {
		if !claim(failure.Key) {
			return errors.New("s3: invalid DeleteObjects error key")
		}
		code := aws.ToString(failure.Code)
		if code == "NoSuchKey" || code == "NotFound" {
			continue
		}
		multi.Errors = append(multi.Errors, filesystem.PathError{Path: *failure.Key, Err: fmt.Errorf("s3: DeleteObjects: %s: %s", code, aws.ToString(failure.Message))})
	}
	return nil
}
