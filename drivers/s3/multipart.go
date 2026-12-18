package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/partlist"
)

const (
	s3MultipartMinPartSize = int64(5 * 1024 * 1024)
	s3MultipartMaxPartSize = int64(5 * 1024 * 1024 * 1024)
)

func (a *Adapter) CreateMultipartUpload(ctx context.Context, path string, opts filesystem.WriteOptions) (filesystem.MultipartUpload, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.MultipartUpload{}, err
	}
	if !opts.Visibility.Valid() {
		return filesystem.MultipartUpload{}, filesystem.ErrInvalidVisibility
	}
	visibility := a.visibility
	if opts.Visibility != "" {
		visibility = opts.Visibility
	}
	if a.disableACL && opts.Visibility != "" {
		return filesystem.MultipartUpload{}, filesystem.ErrUnsupported
	}
	if !opts.Overwrite {
		if err := a.checkTargetAbsent(ctx, path); err != nil {
			return filesystem.MultipartUpload{}, err
		}
	}
	input := &awss3.CreateMultipartUploadInput{
		Bucket: &a.bucket,
		Key:    &path,
	}
	if !a.disableACL {
		if acl := objectACL(visibility); acl != "" {
			input.ACL = acl
		}
	}
	output, err := a.client.CreateMultipartUpload(ctx, input)
	if err != nil {
		return filesystem.MultipartUpload{}, mapError(err)
	}
	return filesystem.MultipartUpload{
		UploadID:    awsString(output.UploadId),
		Path:        path,
		MinPartSize: s3MultipartMinPartSize,
		MaxPartSize: s3MultipartMaxPartSize,
		MaxParts:    partlist.MaxParts,
	}, nil
}

func (a *Adapter) UploadPart(ctx context.Context, path string, uploadID string, partNumber int, r io.Reader, size int64) (filesystem.MultipartUploadPart, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.MultipartUploadPart{}, err
	}
	if r == nil {
		return filesystem.MultipartUploadPart{}, fmt.Errorf("%w: nil reader", filesystem.ErrInvalidPath)
	}
	if !partlist.ValidNumber(partNumber) {
		return filesystem.MultipartUploadPart{}, fmt.Errorf("%w: invalid part number", filesystem.ErrInvalidPath)
	}
	part := int32(partNumber)
	input := &awss3.UploadPartInput{
		Bucket:     &a.bucket,
		Key:        &path,
		UploadId:   &uploadID,
		PartNumber: &part,
		Body:       r,
	}
	if size >= 0 {
		input.ContentLength = &size
	}
	output, err := a.client.UploadPart(ctx, input)
	if err != nil {
		return filesystem.MultipartUploadPart{}, mapError(err)
	}
	return filesystem.MultipartUploadPart{
		PartNumber: partNumber,
		ETag:       awsString(output.ETag),
		Size:       size,
	}, nil
}

func (a *Adapter) ListMultipartUploadParts(ctx context.Context, path string, uploadID string) ([]filesystem.MultipartUploadPart, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parts := make([]filesystem.MultipartUploadPart, 0)
	var marker *string
	previousMarker := 0
	for {
		output, err := a.client.ListParts(ctx, &awss3.ListPartsInput{
			Bucket:           &a.bucket,
			Key:              &path,
			UploadId:         &uploadID,
			MaxParts:         int32Ptr(1000),
			PartNumberMarker: marker,
		})
		if err != nil {
			return nil, mapError(err)
		}
		if output == nil || output.IsTruncated == nil {
			return nil, fmt.Errorf("s3 list parts: missing pagination status")
		}
		next := 0
		if *output.IsTruncated {
			if output.NextPartNumberMarker == nil {
				return nil, fmt.Errorf("s3 list parts: missing next part marker")
			}
			next, err = strconv.Atoi(*output.NextPartNumberMarker)
			if err != nil {
				return nil, fmt.Errorf("s3 list parts: invalid next part marker")
			}
		}
		parts, err = partlist.AppendPage(parts, output.Parts, previousMarker, next, *output.IsTruncated, func(p types.Part) filesystem.MultipartUploadPart {
			if p.PartNumber == nil || p.Size == nil {
				return filesystem.MultipartUploadPart{}
			}
			return filesystem.MultipartUploadPart{PartNumber: int(*p.PartNumber), Size: *p.Size, ETag: awsString(p.ETag)}
		})
		if err != nil {
			return nil, fmt.Errorf("s3 list parts: %w", err)
		}
		if !*output.IsTruncated {
			break
		}
		previousMarker = next
		marker = output.NextPartNumberMarker
	}
	return parts, nil
}

func (a *Adapter) CompleteMultipartUpload(ctx context.Context, path string, uploadID string, parts []filesystem.MultipartUploadPart, opts filesystem.WriteOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !opts.Visibility.Valid() {
		return filesystem.ErrInvalidVisibility
	}
	parts, err := partlist.Manifest(parts, true)
	if err != nil {
		return err
	}
	if !opts.Overwrite {
		if err := a.checkTargetAbsent(ctx, path); err != nil {
			return err
		}
	}

	completed := make([]types.CompletedPart, 0, len(parts))
	for _, part := range parts {
		partNumber := int32(part.PartNumber)
		completed = append(completed, types.CompletedPart{
			ETag:       stringPtr(part.ETag),
			PartNumber: &partNumber,
		})
	}
	input := &awss3.CompleteMultipartUploadInput{
		Bucket:   &a.bucket,
		Key:      &path,
		UploadId: &uploadID,
		MultipartUpload: &types.CompletedMultipartUpload{
			Parts: completed,
		},
	}
	if !opts.Overwrite {
		input.IfNoneMatch = stringPtr("*")
	}
	_, err = a.client.CompleteMultipartUpload(ctx, input)
	var apiErr smithy.APIError
	if !opts.Overwrite && errors.As(err, &apiErr) && apiErr.ErrorCode() == "ConditionalRequestConflict" {
		return fmt.Errorf("%w: %w", filesystem.ErrMultipartConflict, err)
	}
	return mapWriteError(err, opts.Overwrite)
}

func (a *Adapter) AbortMultipartUpload(ctx context.Context, path string, uploadID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := a.client.AbortMultipartUpload(ctx, &awss3.AbortMultipartUploadInput{
		Bucket:   &a.bucket,
		Key:      &path,
		UploadId: &uploadID,
	})
	return mapError(err)
}
