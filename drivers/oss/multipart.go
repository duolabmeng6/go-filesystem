package oss

import (
	"context"
	"fmt"
	"io"

	aliyunoss "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/partlist"
)

const (
	ossMultipartMinPartSize = int64(100 * 1024)
	ossMultipartMaxPartSize = int64(5 * 1024 * 1024 * 1024)
)

func (a *Adapter) CreateMultipartUpload(ctx context.Context, path string, opts filesystem.WriteOptions) (filesystem.MultipartUpload, error) {
	if err := ctx.Err(); err != nil {
		return filesystem.MultipartUpload{}, err
	}
	if !opts.Visibility.Valid() {
		return filesystem.MultipartUpload{}, filesystem.ErrInvalidVisibility
	}
	if !opts.Overwrite {
		if err := a.checkTargetAbsent(ctx, path); err != nil {
			return filesystem.MultipartUpload{}, err
		}
	}
	request := &aliyunoss.InitiateMultipartUploadRequest{
		Bucket: aliyunoss.Ptr(a.bucket),
		Key:    aliyunoss.Ptr(path),
	}
	if !opts.Overwrite {
		request.ForbidOverwrite = aliyunoss.Ptr("true")
	}
	result, err := a.client.InitiateMultipartUpload(ctx, request)
	if err != nil {
		return filesystem.MultipartUpload{}, mapError(err)
	}
	return filesystem.MultipartUpload{
		UploadID:    aliyunoss.ToString(result.UploadId),
		Path:        path,
		MinPartSize: ossMultipartMinPartSize,
		MaxPartSize: ossMultipartMaxPartSize,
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
	request := &aliyunoss.UploadPartRequest{
		Bucket:     aliyunoss.Ptr(a.bucket),
		Key:        aliyunoss.Ptr(path),
		UploadId:   aliyunoss.Ptr(uploadID),
		PartNumber: part,
		Body:       r,
	}
	if size >= 0 {
		request.ContentLength = aliyunoss.Ptr(size)
	}
	result, err := a.client.UploadPart(ctx, request)
	if err != nil {
		return filesystem.MultipartUploadPart{}, mapError(err)
	}
	return filesystem.MultipartUploadPart{
		PartNumber: partNumber,
		ETag:       aliyunoss.ToString(result.ETag),
		Size:       size,
	}, nil
}

func (a *Adapter) ListMultipartUploadParts(ctx context.Context, path string, uploadID string) ([]filesystem.MultipartUploadPart, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parts := make([]filesystem.MultipartUploadPart, 0)
	var marker int32
	for {
		result, err := a.client.ListParts(ctx, &aliyunoss.ListPartsRequest{
			Bucket:           aliyunoss.Ptr(a.bucket),
			Key:              aliyunoss.Ptr(path),
			UploadId:         aliyunoss.Ptr(uploadID),
			MaxParts:         1000,
			PartNumberMarker: marker,
		})
		if err != nil {
			return nil, mapError(err)
		}
		if result == nil {
			return nil, fmt.Errorf("oss list parts: missing response")
		}
		parts, err = partlist.AppendPage(parts, result.Parts, int(marker), int(result.NextPartNumberMarker), result.IsTruncated, func(p aliyunoss.Part) filesystem.MultipartUploadPart {
			return filesystem.MultipartUploadPart{PartNumber: int(p.PartNumber), Size: p.Size, ETag: aliyunoss.ToString(p.ETag)}
		})
		if err != nil {
			return nil, fmt.Errorf("oss list parts: %w", err)
		}
		if !result.IsTruncated {
			break
		}
		marker = result.NextPartNumberMarker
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

	completed := make([]aliyunoss.UploadPart, 0, len(parts))
	for _, part := range parts {
		completed = append(completed, aliyunoss.UploadPart{
			PartNumber: int32(part.PartNumber),
			ETag:       aliyunoss.Ptr(part.ETag),
		})
	}
	visibility := a.visibility
	if opts.Visibility != "" {
		visibility = opts.Visibility
	}
	request := &aliyunoss.CompleteMultipartUploadRequest{
		Bucket:   aliyunoss.Ptr(a.bucket),
		Key:      aliyunoss.Ptr(path),
		UploadId: aliyunoss.Ptr(uploadID),
		CompleteMultipartUpload: &aliyunoss.CompleteMultipartUpload{
			Parts: completed,
		},
		Acl: objectACL(visibility),
	}
	if !opts.Overwrite {
		request.ForbidOverwrite = aliyunoss.Ptr("true")
	}
	_, err = a.client.CompleteMultipartUpload(ctx, request)
	return mapError(err)
}

func (a *Adapter) AbortMultipartUpload(ctx context.Context, path string, uploadID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := a.client.AbortMultipartUpload(ctx, &aliyunoss.AbortMultipartUploadRequest{
		Bucket:   aliyunoss.Ptr(a.bucket),
		Key:      aliyunoss.Ptr(path),
		UploadId: aliyunoss.Ptr(uploadID),
	})
	return mapError(err)
}
