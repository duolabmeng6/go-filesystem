package s3

import (
	"context"
	"errors"
	"strconv"
	"testing"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/duolabmeng6/go-filesystem/internal/objecttest"
)

type metadataListClient struct {
	*mockClient
	pages []*awss3.ListPartsOutput
	calls int
}

func (m *metadataListClient) ListParts(_ context.Context, _ *awss3.ListPartsInput, _ ...func(*awss3.Options)) (*awss3.ListPartsOutput, error) {
	if m.calls >= len(m.pages) {
		return nil, errors.New("unexpected extra page")
	}
	page := m.pages[m.calls]
	m.calls++
	return page, nil
}

func TestListMultipartUploadPartsRejectsInvalidMetadataAndPagination(t *testing.T) {
	number := int32(1)
	size := int64(0)
	etag := "etag"
	valid := types.Part{PartNumber: &number, Size: &size, ETag: &etag}
	negative := int64(-1)
	badNumber := int32(0)
	tests := []struct {
		name  string
		pages []*awss3.ListPartsOutput
	}{
		{"nil response", []*awss3.ListPartsOutput{nil}},
		{"missing pagination status", []*awss3.ListPartsOutput{{}}},
		{"missing number", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{{Size: &size, ETag: &etag}}}}},
		{"invalid number", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{{PartNumber: &badNumber, Size: &size, ETag: &etag}}}}},
		{"missing size", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{{PartNumber: &number, ETag: &etag}}}}},
		{"negative size", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{{PartNumber: &number, Size: &negative, ETag: &etag}}}}},
		{"missing etag", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{{PartNumber: &number, Size: &size}}}}},
		{"empty etag", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{{PartNumber: &number, Size: &size, ETag: stringPtr(" ")}}}}},
		{"missing marker", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(true), Parts: []types.Part{valid}}}},
		{"invalid marker", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(true), NextPartNumberMarker: stringPtr("invalid"), Parts: []types.Part{valid}}}},
		{"marker skips results", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(true), NextPartNumberMarker: stringPtr("2"), Parts: []types.Part{valid}}}},
		{"duplicate part", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{valid, valid}}}},
		{"marker not advanced", []*awss3.ListPartsOutput{{IsTruncated: boolPtr(true), NextPartNumberMarker: stringPtr("1"), Parts: []types.Part{valid}}, {IsTruncated: boolPtr(true), NextPartNumberMarker: stringPtr("1")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &metadataListClient{mockClient: newMockClient(), pages: tt.pages}
			adapter := &Adapter{client: client, bucket: "bucket"}
			parts, err := adapter.ListMultipartUploadParts(context.Background(), "file", "upload")
			if err == nil || parts != nil {
				t.Fatalf("expected error without partial results, got parts=%v err=%v", parts, err)
			}
		})
	}
}

func TestListMultipartUploadPartsAcceptsEmptyPartAndPagination(t *testing.T) {
	one, two := int32(1), int32(2)
	zero, five := int64(0), int64(5)
	client := &metadataListClient{mockClient: newMockClient(), pages: []*awss3.ListPartsOutput{
		{IsTruncated: boolPtr(true), NextPartNumberMarker: stringPtr("1"), Parts: []types.Part{{PartNumber: &one, Size: &zero, ETag: stringPtr("empty")}}},
		{IsTruncated: boolPtr(false), Parts: []types.Part{{PartNumber: &two, Size: &five, ETag: stringPtr("five")}}},
	}}
	adapter := &Adapter{client: client, bucket: "bucket"}
	parts, err := adapter.ListMultipartUploadParts(context.Background(), "file", "upload")
	if err != nil || len(parts) != 2 || parts[0].Size != 0 || parts[1].Size != 5 || client.calls != 2 {
		t.Fatalf("unexpected parts=%v calls=%d err=%v", parts, client.calls, err)
	}
}

func TestPartMetadataProduct(t *testing.T) {
	for _, n := range []int32{-1, 0, 1, 9999, 10000, 10001} {
		for _, size := range []int64{-1, 0, 1, 1 << 32, 5 << 30, 5<<30 + 1} {
			for _, tag := range []string{"", " ", "etag"} {
				valid := n >= 1 && n <= 10000 && size >= 0 && size <= 5<<30 && tag == "etag"
				client := &metadataListClient{mockClient: newMockClient(), pages: []*awss3.ListPartsOutput{{IsTruncated: boolPtr(false), Parts: []types.Part{{PartNumber: &n, Size: &size, ETag: &tag}}}}}
				a := &Adapter{client: client, bucket: "bucket"}
				parts, err := a.ListMultipartUploadParts(t.Context(), "key", "id")
				if valid {
					if err != nil || len(parts) != 1 || parts[0].PartNumber != int(n) || parts[0].Size != size || parts[0].ETag != tag {
						t.Fatalf("lost part %d %d %q: %v %v", n, size, tag, parts, err)
					}
				} else if err == nil || parts != nil {
					t.Fatalf("accepted part %d %d %q", n, size, tag)
				}
			}
		}
	}
}

func BenchmarkListParts(b *testing.B) {
	c := &metadataListClient{}
	for i := range 10 {
		page := &awss3.ListPartsOutput{IsTruncated: boolPtr(i < 9), NextPartNumberMarker: stringPtr(strconv.Itoa((i + 1) * 1000))}
		for j := range 1000 {
			size := int64(1)
			page.Parts = append(page.Parts, types.Part{PartNumber: int32Ptr(int32(i*1000 + j + 1)), Size: &size, ETag: stringPtr("tag")})
		}
		c.pages = append(c.pages, page)
	}
	a := &Adapter{client: c, bucket: "bucket"}
	for b.Loop() {
		c.calls = 0
		parts, err := a.ListMultipartUploadParts(b.Context(), "key", "upload")
		if err != nil || len(parts) != 10000 || parts[9999].PartNumber != 10000 {
			b.Fatal(len(parts), err)
		}
	}
}

type receiptClient struct {
	Client
	objecttest.Receipt
}

func (c *receiptClient) CreateMultipartUpload(context.Context, *awss3.CreateMultipartUploadInput, ...func(*awss3.Options)) (*awss3.CreateMultipartUploadOutput, error) {
	if c.Missing {
		return nil, nil
	}
	return &awss3.CreateMultipartUploadOutput{UploadId: c.Tag}, nil
}
func (c *receiptClient) UploadPart(context.Context, *awss3.UploadPartInput, ...func(*awss3.Options)) (*awss3.UploadPartOutput, error) {
	c.Calls++
	if c.Missing {
		return nil, nil
	}
	return &awss3.UploadPartOutput{ETag: c.Tag}, nil
}
func TestUploadReceipts(t *testing.T) {
	c := new(receiptClient)
	objecttest.UploadReceipts(t, &Adapter{client: c}, &c.Receipt)
}
