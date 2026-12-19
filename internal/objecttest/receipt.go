package objecttest

import (
	"errors"
	"strings"
	"testing"

	fs "github.com/duolabmeng6/go-filesystem"
)

type Receipt struct {
	Tag     *string
	Calls   int
	Missing bool
}

func UploadReceipts(t *testing.T, a fs.MultipartUploader, c *Receipt) {
	for _, tag := range []string{"", " ", "ok", "nil", "absent"} {
		c.Missing = tag == "absent"
		c.Tag = &tag
		if tag == "nil" {
			c.Tag = nil
		}
		_, err := a.CreateMultipartUpload(t.Context(), "file", fs.DefaultWriteOptions())
		if (err == nil) != (tag == "ok") {
			t.Errorf("id=%q err=%v", tag, err)
		}
		for _, n := range []int64{-2, -1, 0, 5 << 30, 5<<30 + 1} {
			c.Calls = 0
			_, err := a.UploadPart(t.Context(), "file", "id", 1, strings.NewReader(""), n)
			valid := n >= -1 && n <= 5<<30
			if valid && (c.Calls != 1 || (err == nil) != (tag == "ok")) || !valid && (c.Calls != 0 || !errors.Is(err, fs.ErrInvalidPath)) {
				t.Errorf("tag=%q n=%d calls=%d err=%v", tag, n, c.Calls, err)
			}
		}
	}
}
