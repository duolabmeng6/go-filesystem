// Package partlist validates ordered multipart manifests across storage drivers.
package partlist

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"

	fs "github.com/duolabmeng6/go-filesystem"
)

const MaxParts = 10000
const MaxSize int64 = 5 << 30

type part = fs.MultipartUploadPart

func ValidNumber(n int) bool { return n >= 1 && n <= MaxParts }

func compare(a, b part) int { return cmp.Compare(a.PartNumber, b.PartNumber) }

// Manifest returns a read-only view. Local uploads can recover omitted tags
// from their stored metadata, but cloud completions must include every tag.
func Manifest(parts []part, requireTag bool) ([]part, error) {
	if len(parts) == 0 || len(parts) > MaxParts {
		return nil, fmt.Errorf("%w: invalid part count", fs.ErrInvalidPath)
	}
	if !slices.IsSortedFunc(parts, compare) {
		parts = slices.Clone(parts)
		slices.SortFunc(parts, compare)
	}
	if err := validate(parts, 0, requireTag); err != nil {
		return nil, fmt.Errorf("%w: %v", fs.ErrInvalidPath, err)
	}
	return parts, nil
}

func validate(parts []part, previous int, requireTag bool) error {
	for _, p := range parts {
		if !ValidNumber(p.PartNumber) || p.PartNumber <= previous {
			return fmt.Errorf("invalid or duplicate part number %d", p.PartNumber)
		}
		if requireTag && strings.TrimSpace(p.ETag) == "" {
			return fmt.Errorf("missing ETag for part %d", p.PartNumber)
		}
		previous = p.PartNumber
	}
	return nil
}

// AppendPage owns the output. Each page starts strictly above the previous
// maximum, so only the current page can contain duplicates or need sorting.
func AppendPage[T any](parts []part, page []T, marker, next int, more bool, decode func(T) part) ([]part, error) {
	if len(page) > MaxParts-len(parts) {
		return nil, fmt.Errorf("too many parts")
	}
	start := len(parts)
	parts = slices.Grow(parts, len(page))
	for _, raw := range page {
		p := decode(raw)
		if p.Size < 0 || p.Size > MaxSize {
			return nil, fmt.Errorf("invalid part size")
		}
		parts = append(parts, p)
	}
	current := parts[start:]
	if !slices.IsSortedFunc(current, compare) {
		slices.SortFunc(current, compare)
	}
	if err := validate(current, marker, true); err != nil {
		return nil, err
	}
	if more && (len(page) == 0 || next != parts[len(parts)-1].PartNumber) {
		return nil, fmt.Errorf("invalid next part marker")
	}
	return parts, nil
}

func CheckUpload(number int, r io.Reader, size int64) error {
	if r == nil || !ValidNumber(number) || size < -1 || size > MaxSize {
		return fmt.Errorf("%w: invalid multipart reader, number or size", fs.ErrInvalidPath)
	}
	return nil
}

func Session(path string, id *string, minSize int64) (fs.MultipartUpload, error) {
	if id == nil || strings.TrimSpace(*id) == "" {
		return fs.MultipartUpload{}, fmt.Errorf("missing multipart upload ID")
	}
	return fs.MultipartUpload{Path: path, UploadID: *id, MinPartSize: minSize, MaxPartSize: MaxSize, MaxParts: MaxParts}, nil
}

func Receipt(number int, tag *string, size int64) (part, error) {
	if tag == nil || strings.TrimSpace(*tag) == "" {
		return part{}, fmt.Errorf("missing ETag for part %d", number)
	}
	return part{PartNumber: number, ETag: *tag, Size: size}, nil
}
