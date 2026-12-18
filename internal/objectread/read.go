// Package objectread validates full object responses from OSS and S3.
package objectread

import (
	"fmt"
	"io"
	"net/http"
)

// Full returns the unwrapped SDK stream so optional capabilities remain intact.
func Full(driver string, body io.ReadCloser, status int, contentRange, contentType *string) (io.ReadCloser, string, error) {
	if contentRange != nil || (status != 0 && status != http.StatusOK && status != http.StatusNonAuthoritativeInfo) {
		if body != nil {
			_ = body.Close()
		}
		return nil, "", fmt.Errorf("%s: unexpected partial or incomplete GetObject response (status %d)", driver, status)
	}
	if body == nil {
		return nil, "", fmt.Errorf("%s: GetObject response has no body", driver)
	}
	return body, Type(contentType), nil
}

func Type(value *string) string {
	if value == nil {
		return "application/octet-stream"
	}
	return *value
}
