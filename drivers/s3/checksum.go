package s3

import (
	"context"
	"crypto/sha256"
	"encoding/base64"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/duolabmeng6/go-filesystem"
)

// FullSHA256 只接受服务端明确标记的整对象 SHA-256，不推断 ETag 或分段摘要的含义。
func (a *Adapter) FullSHA256(ctx context.Context, path string) ([sha256.Size]byte, int64, error) {
	var zero [sha256.Size]byte
	if err := ctx.Err(); err != nil {
		return zero, 0, err
	}
	out, err := a.client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: &a.bucket, Key: &path, ChecksumMode: types.ChecksumModeEnabled}, func(o *awss3.Options) {
		o.APIOptions = append(o.APIOptions, awsmiddleware.AddRawResponseToMetadata)
	})
	if err != nil {
		return zero, 0, mapError(err)
	}
	if out == nil || out.ChecksumType != types.ChecksumTypeFullObject || out.ContentLength == nil || *out.ContentLength < 0 ||
		out.ContentRange != nil || out.ContentEncoding != nil || aws.ToBool(out.DeleteMarker) || out.ArchiveStatus != "" ||
		(out.StorageClass != "" && out.StorageClass != types.StorageClassStandard) {
		return zero, 0, filesystem.ErrUnsupported
	}
	resp, ok := awsmiddleware.GetRawResponse(out.ResultMetadata).(*smithyhttp.Response)
	if !ok || resp == nil || resp.Response == nil || resp.StatusCode != 200 || len(resp.Header.Values("X-Amz-Checksum-Sha256")) != 1 || len(resp.Header.Values("X-Amz-Checksum-Type")) != 1 {
		return zero, 0, filesystem.ErrUnsupported
	}
	value := aws.ToString(out.ChecksumSHA256)
	sum, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(sum) != sha256.Size || base64.StdEncoding.EncodeToString(sum) != value {
		return zero, 0, filesystem.ErrUnsupported
	}
	return [sha256.Size]byte(sum), *out.ContentLength, nil
}
