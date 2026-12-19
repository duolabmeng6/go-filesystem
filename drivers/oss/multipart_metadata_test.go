package oss

import (
	"context"
	"errors"
	"testing"

	aliyunoss "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/duolabmeng6/go-filesystem/internal/objecttest"
)

type metadataListClient struct {
	*mockClient
	pages []*aliyunoss.ListPartsResult
	calls int
}

func (m *metadataListClient) ListParts(_ context.Context, _ *aliyunoss.ListPartsRequest, _ ...func(*aliyunoss.Options)) (*aliyunoss.ListPartsResult, error) {
	if m.calls >= len(m.pages) {
		return nil, errors.New("unexpected extra page")
	}
	page := m.pages[m.calls]
	m.calls++
	return page, nil
}

func TestListMultipartUploadPartsRejectsInvalidMetadataAndPagination(t *testing.T) {
	valid := aliyunoss.Part{PartNumber: 1, Size: 0, ETag: aliyunoss.Ptr("etag")}
	tests := []struct {
		name  string
		pages []*aliyunoss.ListPartsResult
	}{
		{"nil response", []*aliyunoss.ListPartsResult{nil}},
		{"missing number", []*aliyunoss.ListPartsResult{{Parts: []aliyunoss.Part{{Size: 1, ETag: aliyunoss.Ptr("etag")}}}}},
		{"negative size", []*aliyunoss.ListPartsResult{{Parts: []aliyunoss.Part{{PartNumber: 1, Size: -1, ETag: aliyunoss.Ptr("etag")}}}}},
		{"missing etag", []*aliyunoss.ListPartsResult{{Parts: []aliyunoss.Part{{PartNumber: 1, Size: 0}}}}},
		{"empty etag", []*aliyunoss.ListPartsResult{{Parts: []aliyunoss.Part{{PartNumber: 1, ETag: aliyunoss.Ptr(" ")}}}}},
		{"missing marker", []*aliyunoss.ListPartsResult{{IsTruncated: true, Parts: []aliyunoss.Part{valid}}}},
		{"marker skips results", []*aliyunoss.ListPartsResult{{IsTruncated: true, NextPartNumberMarker: 2, Parts: []aliyunoss.Part{valid}}}},
		{"duplicate part", []*aliyunoss.ListPartsResult{{Parts: []aliyunoss.Part{valid, valid}}}},
		{"marker not advanced", []*aliyunoss.ListPartsResult{{IsTruncated: true, NextPartNumberMarker: 1, Parts: []aliyunoss.Part{valid}}, {IsTruncated: true, NextPartNumberMarker: 1}}},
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
	client := &metadataListClient{mockClient: newMockClient(), pages: []*aliyunoss.ListPartsResult{
		{IsTruncated: true, NextPartNumberMarker: 1, Parts: []aliyunoss.Part{{PartNumber: 1, Size: 0, ETag: aliyunoss.Ptr("empty")}}},
		{Parts: []aliyunoss.Part{{PartNumber: 2, Size: 5, ETag: aliyunoss.Ptr("five")}}},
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
				client := &metadataListClient{mockClient: newMockClient(), pages: []*aliyunoss.ListPartsResult{{Parts: []aliyunoss.Part{{PartNumber: n, Size: size, ETag: &tag}}}}}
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
		page := &aliyunoss.ListPartsResult{IsTruncated: i < 9, NextPartNumberMarker: int32((i + 1) * 1000)}
		for j := range 1000 {
			page.Parts = append(page.Parts, aliyunoss.Part{PartNumber: int32(i*1000 + j + 1), Size: 1, ETag: aliyunoss.Ptr("tag")})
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

func (c *receiptClient) InitiateMultipartUpload(context.Context, *aliyunoss.InitiateMultipartUploadRequest, ...func(*aliyunoss.Options)) (*aliyunoss.InitiateMultipartUploadResult, error) {
	if c.Missing {
		return nil, nil
	}
	return &aliyunoss.InitiateMultipartUploadResult{UploadId: c.Tag}, nil
}
func (c *receiptClient) UploadPart(context.Context, *aliyunoss.UploadPartRequest, ...func(*aliyunoss.Options)) (*aliyunoss.UploadPartResult, error) {
	c.Calls++
	if c.Missing {
		return nil, nil
	}
	return &aliyunoss.UploadPartResult{ETag: c.Tag}, nil
}
func TestUploadReceipts(t *testing.T) {
	c := new(receiptClient)
	objecttest.UploadReceipts(t, &Adapter{client: c}, &c.Receipt)
}
