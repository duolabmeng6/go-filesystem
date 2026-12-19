// Package objectread validates object download responses.
package objectread

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/duolabmeng6/go-filesystem"
)

// Response preserves the original SDK stream. Only an explicit range request
// may receive a partial body, and only for the exact interval requested.
func Response(driver string, body io.ReadCloser, status int, contentRange *string, contentType string, length int64, requested *filesystem.ByteRange) (filesystem.RangeResponse, error) {
	if body == nil {
		return filesystem.RangeResponse{}, fmt.Errorf("%s: download response has no body", driver)
	}
	partial := status == http.StatusPartialContent
	valid := contentRange == nil && (status == http.StatusOK || status == http.StatusNonAuthoritativeInfo || status == 0 && requested == nil)
	if partial && requested != nil && contentRange != nil {
		want := fmt.Sprintf("bytes %d-%d/%d", requested.Start, requested.Start+requested.Length-1, requested.Size)
		valid = *contentRange == want && length == requested.Length
	}
	if !valid {
		_ = body.Close()
		return filesystem.RangeResponse{}, fmt.Errorf("%s: unexpected partial or incomplete download response (status %d)", driver, status)
	}
	return filesystem.RangeResponse{Body: body, ContentType: contentType, Partial: partial}, nil
}

func Type(value *string) string {
	if value == nil {
		return "application/octet-stream"
	}
	return *value
}

func Info(path string, size int64, modified *time.Time, dir bool) filesystem.FileInfo {
	info := filesystem.FileInfo{Path: path, Size: size, IsDir: dir}
	if modified != nil {
		info.LastModified = *modified
	}
	return info
}
