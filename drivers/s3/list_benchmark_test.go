package s3

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/duolabmeng6/go-filesystem"
)

type listingClient struct {
	Client
	result awss3.ListObjectsV2Output
}

func (c *listingClient) ListObjectsV2(context.Context, *awss3.ListObjectsV2Input, ...func(*awss3.Options)) (*awss3.ListObjectsV2Output, error) {
	return &c.result, nil
}

func BenchmarkObjectPage(b *testing.B) {
	for _, shape := range []string{"mixed", "files", "directories", "unordered"} {
		b.Run(shape, func(b *testing.B) {
			client := new(listingClient)
			for i := range 1000 {
				key := fmt.Sprintf("root/entry-%04d", i)
				if shape == "unordered" {
					key = fmt.Sprintf("root/entry-%04d", i*193%1000)
				}
				if shape == "directories" || (shape != "files" && i%2 == 0) {
					client.result.CommonPrefixes = append(client.result.CommonPrefixes, types.CommonPrefix{Prefix: aws.String(key + "/")})
				} else {
					client.result.Contents = append(client.result.Contents, types.Object{Key: aws.String(key)})
				}
			}
			a := Adapter{client: client}
			b.ReportAllocs()
			for b.Loop() {
				page, err := a.ListPage(b.Context(), "root", filesystem.ListOptions{})
				if err != nil || len(page.Items) != 1000 {
					b.Fatal(err, len(page.Items))
				}
			}
		})
	}
}
