package s3

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/duolabmeng6/go-filesystem"
)

type batchClient struct {
	*mockClient
	requests [][]string
	reply    func(*awss3.DeleteObjectsOutput) error
}

func (c *batchClient) DeleteObjects(_ context.Context, in *awss3.DeleteObjectsInput, _ ...func(*awss3.Options)) (*awss3.DeleteObjectsOutput, error) {
	if aws.ToString(in.Bucket) != "bucket" || in.Delete == nil || aws.ToBool(in.Delete.Quiet) {
		return nil, errors.New("expected verbose bucket deletion")
	}
	var keys []string
	out := &awss3.DeleteObjectsOutput{}
	for _, obj := range in.Delete.Objects {
		keys = append(keys, aws.ToString(obj.Key))
		out.Deleted = append(out.Deleted, types.DeletedObject{Key: obj.Key})
	}
	c.requests = append(c.requests, keys)
	slices.Reverse(out.Deleted)
	if c.reply != nil {
		if err := c.reply(out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func batchDisk(t *testing.T, c Client) *filesystem.Disk {
	t.Helper()
	d, err := NewDisk(t.Context(), Config{Bucket: "bucket", Region: "us-east-1", PathPrefix: "sandbox", Client: c})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestBulkDeleteBatches(t *testing.T) {
	for _, n := range []int{0, 1, 2, 999, 1000, 1001, 2001} {
		c := &batchClient{mockClient: newMockClient()}
		d := batchDisk(t, c)
		var keys, want []string
		for i := range n {
			k := fmt.Sprintf("目录/%d & <a>", i)
			keys = append(keys, k, k)
			want = append(want, "sandbox/"+k)
		}
		if err := d.DeleteMany(t.Context(), keys, filesystem.WithIgnoreMissing()); err != nil {
			t.Fatal(err)
		}
		if len(c.requests) != (n+999)/1000 || !slices.Equal(slices.Concat(c.requests...), want) {
			t.Fatalf("%d keys: %d batches", n, len(c.requests))
		}
		for _, batch := range c.requests {
			if len(batch) > 1000 {
				t.Fatal("batch too large")
			}
		}
	}
}

func TestBulkDeleteReceipts(t *testing.T) {
	for _, mode := range []string{"denied", "missing", "duplicate", "outside", "conflict", "empty", "notfound", "transport"} {
		t.Run(mode, func(t *testing.T) {
			c := &batchClient{mockClient: newMockClient()}
			c.reply = func(out *awss3.DeleteObjectsOutput) error {
				switch mode {
				case "denied", "notfound", "conflict":
					code := "AccessDenied"
					if mode == "notfound" {
						code = "NoSuchKey"
					}
					out.Errors = []types.Error{{Key: aws.String("sandbox/b"), Code: &code}}
					if mode != "conflict" {
						out.Deleted = out.Deleted[1:]
					}
				case "missing":
					out.Deleted = out.Deleted[1:]
				case "duplicate":
					out.Deleted[0] = out.Deleted[1]
				case "outside":
					out.Deleted[0].Key = aws.String("outside")
				case "empty":
					out.Deleted = nil
				case "transport":
					return context.DeadlineExceeded
				}
				return nil
			}
			err := batchDisk(t, c).DeleteMany(t.Context(), []string{"a", "b"}, filesystem.WithIgnoreMissing())
			if (err == nil) != (mode == "notfound") || len(c.requests) != 1 {
				t.Fatalf("unexpected result %v, requests %d", err, len(c.requests))
			}
			if mode == "denied" {
				var multi *filesystem.MultiError
				if !errors.As(err, &multi) || len(multi.Errors) != 1 || multi.Errors[0].Path != "b" {
					t.Fatalf("wrong scoped failure %v", err)
				}
			}
			if mode == "transport" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
		})
	}
}

func TestBulkDeleteCancellationAndCompatibility(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &batchClient{mockClient: newMockClient(), reply: func(*awss3.DeleteObjectsOutput) error { cancel(); return nil }}
	d := batchDisk(t, c)
	keys := make([]string, 1001)
	for i := range keys {
		keys[i] = fmt.Sprint(i)
	}
	if err := d.DeleteMany(ctx, keys, filesystem.WithIgnoreMissing()); !errors.Is(err, context.Canceled) || len(c.requests) != 1 {
		t.Fatalf("cancellation %v calls %d", err, len(c.requests))
	}
	if err := d.DeleteMany(t.Context(), []string{"missing"}); !errors.Is(err, filesystem.ErrNotFound) || len(c.requests) != 1 {
		t.Fatal("strict delete used bulk")
	}
	legacy := newMockClient()
	legacy.objects["sandbox/exists"] = mockObject{}
	if err := batchDisk(t, legacy).DeleteMany(t.Context(), []string{"exists", "missing"}, filesystem.WithIgnoreMissing()); err != nil || len(legacy.objects) != 0 {
		t.Fatalf("legacy client: %v", err)
	}
}

func TestBulkDeleteNeverReplaysSubmittedBatch(t *testing.T) {
	c := &batchClient{mockClient: newMockClient()}
	c.objects["sandbox/a"] = mockObject{}
	c.reply = func(*awss3.DeleteObjectsOutput) error { return filesystem.ErrUnsupported }
	err := batchDisk(t, c).DeleteMany(t.Context(), []string{"a"}, filesystem.WithIgnoreMissing())
	if err == nil || len(c.requests) != 1 || len(c.objects) != 1 {
		t.Fatalf("resubmitted after transport failure: %v", err)
	}
}
