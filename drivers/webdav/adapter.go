package webdav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/duolabmeng6/go-filesystem"
	"github.com/duolabmeng6/go-filesystem/internal/objectread"
	"github.com/duolabmeng6/go-filesystem/internal/uploadbody"
	"github.com/duolabmeng6/go-filesystem/listing"
)

// ErrCollectionNameTooLong 表示服务端明确拒绝过长的集合名。
var ErrCollectionNameTooLong = fmt.Errorf("%w: webdav collection name too long", filesystem.ErrInvalidPath)

type Adapter struct {
	base               *url.URL
	username, password string
	client             *http.Client
}

func ParseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid WebDAV address")
	}
	if strings.Contains(u.Path, "\\") || strings.Contains(u.Path, "//") || strings.ContainsRune(u.Path, 0) || path.Clean(u.Path) != strings.TrimRight(u.Path, "/") && u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("invalid WebDAV address path")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	u.RawPath = ""
	return u, nil
}
func NewFactory() filesystem.DriverFactory {
	return NewFactoryWithTransport(nil)
}

// NewFactoryWithTransport 使用指定连接池，保留超时和拒绝重定向的规则。nil 使用默认连接池。
func NewFactoryWithTransport(transport http.RoundTripper) filesystem.DriverFactory {
	return func(_ context.Context, cfg filesystem.DiskConfig) (filesystem.Adapter, error) {
		get := func(k string) string { v, _ := cfg.Options[k].(string); return v }
		u, err := ParseURL(get("url"))
		if err != nil {
			return nil, err
		}
		return &Adapter{base: u, username: get("username"), password: get("password"), client: &http.Client{Transport: transport, Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
	}
}
func (a *Adapter) Capabilities() filesystem.CapabilitySet {
	return filesystem.NewCapabilitySet(filesystem.CapabilityDirectory, filesystem.CapabilityCopy, filesystem.CapabilityMove)
}
func (a *Adapter) DirectorySemantics() filesystem.DirectorySemantics { return filesystem.DirectoryReal }
func (a *Adapter) target(p string) (string, error) {
	n, e := filesystem.NormalizePath(p)
	if e != nil {
		return "", e
	}
	u := *a.base
	u.Path = a.base.Path + n
	u.RawPath = ""
	return u.String(), nil
}
func (a *Adapter) request(ctx context.Context, method, p string, body io.Reader, headers map[string]string) (*http.Response, error) {
	target, e := a.target(p)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, method, target, body)
	if e != nil {
		return nil, e
	}
	switch f := body.(type) {
	case *io.SectionReader:
		req.ContentLength = f.Size()
		if f.Size() == 0 {
			req.Body = http.NoBody
		}
	case *os.File:
		if stat, err := f.Stat(); err == nil {
			req.ContentLength = stat.Size()
		}
	}
	req.SetBasicAuth(a.username, a.password)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, e := a.client.Do(req)
	if e != nil {
		return nil, fmt.Errorf("webdav connection: %w", e)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		if method == "MKCOL" && res.StatusCode == http.StatusBadRequest {
			// Only expose a recognized reason. Other server messages can include credentials.
			var failure struct {
				Message string `xml:"message"`
			}
			if xml.NewDecoder(io.LimitReader(res.Body, 8<<10)).Decode(&failure) == nil && strings.EqualFold(strings.TrimSpace(failure.Message), "sandbox name is too long") {
				return nil, ErrCollectionNameTooLong
			}
		}
		switch res.StatusCode {
		case 404:
			return nil, filesystem.ErrNotFound
		case 412:
			return nil, filesystem.ErrAlreadyExists
		case 401, 403:
			return nil, fmt.Errorf("webdav authentication: HTTP %d", res.StatusCode)
		default:
			return nil, fmt.Errorf("webdav request: HTTP %d", res.StatusCode)
		}
	}
	if method == http.MethodGet && headers["Range"] != "" {
		// OpenRange validates the actual range and declared length.
		return res, nil
	}
	if !completedResponse(method, res.StatusCode) || method == http.MethodGet && res.Header.Get("Content-Range") != "" {
		res.Body.Close()
		return nil, fmt.Errorf("webdav %s: unexpected HTTP %d response", method, res.StatusCode)
	}
	if res.StatusCode == http.StatusMultiStatus && method != "PROPFIND" {
		var result struct {
			XMLName   xml.Name `xml:"multistatus"`
			Responses []struct {
				Status string `xml:"status"`
			} `xml:"response"`
		}
		err := xml.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&result)
		res.Body.Close()
		if err != nil || len(result.Responses) == 0 {
			return nil, fmt.Errorf("webdav invalid multistatus response")
		}
		for _, item := range result.Responses {
			fields := strings.Fields(item.Status)
			if len(fields) < 2 || len(fields[1]) != 3 {
				return nil, fmt.Errorf("webdav operation partially failed")
			}
			status, err := strconv.Atoi(fields[1])
			if err != nil || status == http.StatusMultiStatus || !completedResponse(method, status) {
				return nil, fmt.Errorf("webdav operation partially failed")
			}
		}
		res.Body = io.NopCloser(strings.NewReader(""))
	}
	return res, nil
}

// An accepted asynchronous operation does not confirm that a write completed.
// Explicit byte ranges are checked separately in OpenRange.
func completedResponse(method string, status int) bool {
	switch method {
	case http.MethodGet:
		return status == http.StatusOK || status == http.StatusNonAuthoritativeInfo
	case "PROPFIND":
		return status == http.StatusMultiStatus || status == http.StatusOK
	case http.MethodPut, "MKCOL":
		return status == http.StatusOK || status == http.StatusCreated || status == http.StatusNonAuthoritativeInfo || status == http.StatusNoContent
	case http.MethodDelete, "COPY", "MOVE":
		return status == http.StatusOK || status == http.StatusCreated || status == http.StatusNonAuthoritativeInfo || status == http.StatusNoContent || status == http.StatusMultiStatus
	default:
		return false
	}
}

type multistatus struct {
	XMLName   xml.Name `xml:"multistatus"`
	Responses []struct {
		Href      string `xml:"href"`
		Propstats []struct {
			Status string `xml:"status"`
			Prop   struct {
				Size     *string `xml:"getcontentlength"`
				Modified *string `xml:"getlastmodified"`
				Resource *struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

func (a *Adapter) propfind(ctx context.Context, p, depth string) ([]filesystem.FileInfo, error) {
	res, e := a.request(ctx, "PROPFIND", p, strings.NewReader(`<?xml version="1.0"?><propfind xmlns="DAV:"><prop><resourcetype/><getcontentlength/><getlastmodified/></prop></propfind>`), map[string]string{"Depth": depth, "Content-Type": "application/xml"})
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	var data multistatus
	if e = xml.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&data); e != nil {
		return nil, fmt.Errorf("webdav response: %w", e)
	}
	items := make([]filesystem.FileInfo, 0, len(data.Responses))
	for _, v := range data.Responses {
		u, e := url.Parse(v.Href)
		if e != nil {
			return nil, e
		}
		if u.IsAbs() && !strings.EqualFold(u.Host, a.base.Host) {
			return nil, fmt.Errorf("webdav response outside root")
		}
		decoded := u.Path
		if decoded == strings.TrimSuffix(a.base.Path, "/") {
			decoded = a.base.Path
		}
		if !strings.HasPrefix(decoded, a.base.Path) {
			return nil, fmt.Errorf("webdav response outside root")
		}
		name := strings.TrimSuffix(strings.TrimPrefix(decoded, a.base.Path), "/")
		norm, e := filesystem.NormalizePath(name)
		if e != nil || norm != name {
			return nil, filesystem.ErrInvalidPath
		}
		var info filesystem.FileInfo
		info.Path = name
		foundResource := false
		foundSize := false
		foundModified := false
		for _, ps := range v.Propstats {
			fields := strings.Fields(ps.Status)
			if len(fields) < 2 {
				return nil, fmt.Errorf("webdav response invalid property status")
			}
			status, err := strconv.Atoi(fields[1])
			if err != nil || status < 100 || status > 599 {
				return nil, fmt.Errorf("webdav response invalid property status")
			}
			// A propstat only supplies usable properties when its representation
			// is complete; 202 or 206 must not be mistaken for confirmed data.
			if status != http.StatusOK && status != http.StatusNonAuthoritativeInfo {
				if status >= 200 && status < 300 {
					return nil, fmt.Errorf("webdav response incomplete property status: HTTP %d", status)
				}
				continue
			}
			if ps.Prop.Resource != nil {
				isDir := ps.Prop.Resource.Collection != nil
				if foundResource && info.IsDir != isDir {
					return nil, fmt.Errorf("webdav response conflicting resource types")
				}
				info.IsDir, foundResource = isDir, true
			}
			if ps.Prop.Size != nil {
				size, err := strconv.ParseInt(strings.TrimSpace(*ps.Prop.Size), 10, 64)
				if err != nil || size < 0 || foundSize && info.Size != size {
					return nil, fmt.Errorf("webdav response invalid content length")
				}
				info.Size, foundSize = size, true
			}
			if ps.Prop.Modified != nil && *ps.Prop.Modified != "" {
				modified, err := http.ParseTime(*ps.Prop.Modified)
				if err != nil || foundModified && !info.LastModified.Equal(modified) {
					return nil, fmt.Errorf("webdav response invalid modification time")
				}
				info.LastModified, foundModified = modified, true
			}
		}
		if !foundResource {
			return nil, fmt.Errorf("webdav response missing resource type")
		}
		items = append(items, info)
	}
	return items, nil
}
func (a *Adapter) Stat(ctx context.Context, p string) (filesystem.FileInfo, error) {
	n, e := filesystem.NormalizePath(p)
	if e != nil {
		return filesystem.FileInfo{}, e
	}
	items, e := a.propfind(ctx, n, "0")
	if e != nil {
		return filesystem.FileInfo{}, e
	}
	if len(items) != 1 || items[0].Path != n {
		return filesystem.FileInfo{}, fmt.Errorf("webdav response does not identify requested resource")
	}
	return items[0], nil
}
func (a *Adapter) Exists(ctx context.Context, p string) (bool, error) {
	_, e := a.Stat(ctx, p)
	if errors.Is(e, filesystem.ErrNotFound) {
		return false, nil
	}
	return e == nil, e
}
func (a *Adapter) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	res, e := a.request(ctx, "GET", p, nil, nil)
	if e != nil {
		return nil, e
	}
	return res.Body, nil
}

// OpenRange 读取单段内容，服务端忽略 Range 时保留完整响应。
func (a *Adapter) OpenRange(ctx context.Context, p string, r filesystem.ByteRange) (filesystem.RangeResponse, error) {
	header, err := r.Header()
	if err != nil {
		return filesystem.RangeResponse{}, err
	}
	res, err := a.request(ctx, http.MethodGet, p, nil, map[string]string{"Range": header})
	if err != nil {
		return filesystem.RangeResponse{}, err
	}
	var actual *string
	if values := res.Header.Values("Content-Range"); len(values) > 0 {
		value := strings.Join(values, ",")
		actual = &value
	}
	return objectread.Response("webdav", res.Body, res.StatusCode, actual, "", res.ContentLength, &r)
}

func (a *Adapter) Write(ctx context.Context, p string, r io.Reader, o filesystem.WriteOptions) error {
	n, e := filesystem.NormalizePath(p)
	if e != nil || n == "" || r == nil {
		return filesystem.ErrInvalidPath
	}
	if !o.Visibility.Valid() {
		return filesystem.ErrInvalidVisibility
	}
	if e = a.ensureParent(ctx, n); e != nil {
		return e
	}
	if !o.Overwrite {
		exists, err := a.Exists(ctx, n)
		if err != nil {
			return err
		}
		if exists {
			return filesystem.ErrAlreadyExists
		}
	}
	// net/http supplies the exact remaining length for in-memory readers.
	switch r.(type) {
	case *bytes.Reader, *bytes.Buffer, *strings.Reader:
	default:
		// Some servers reject chunked PUT. Spool only unknown-length streams.
		body, _, cleanup, err := uploadbody.Spool(ctx, r, "afile-webdav-*")
		if err != nil {
			return err
		}
		defer cleanup()
		r = body
	}
	h := map[string]string{}
	if !o.Overwrite {
		h["If-None-Match"] = "*"
	}
	res, e := a.request(ctx, "PUT", n, r, h)
	if e != nil {
		return e
	}
	return res.Body.Close()
}
func (a *Adapter) ensureParent(ctx context.Context, p string) error {
	dir := path.Dir(p)
	if dir == "." {
		return nil
	}
	return a.MakeDirectory(ctx, dir, filesystem.DirectoryOptions{})
}

// DirectoryCheckError 表示目录检查失败，本次 MakeDirectory 尚未发送任何 MKCOL。
// Path 是检查失败的相对路径，可能是目标的父目录。
type DirectoryCheckError struct {
	Path  string
	cause error
}

func (e *DirectoryCheckError) Error() string { return e.cause.Error() }
func (e *DirectoryCheckError) Unwrap() error { return e.cause }

func (a *Adapter) MakeDirectory(ctx context.Context, p string, o filesystem.DirectoryOptions) error {
	if !o.Visibility.Valid() {
		return filesystem.ErrInvalidVisibility
	}
	n, e := filesystem.NormalizePath(p)
	if e != nil {
		return e
	}
	// 只在明确缺失时回溯。已有目录无需逐层探测，也不跨请求缓存。
	var missing []string
	for cur := n; cur != "" && cur != "."; cur = path.Dir(cur) {
		info, err := a.Stat(ctx, cur)
		if errors.Is(err, filesystem.ErrNotFound) {
			missing = append(missing, cur)
			continue
		}
		if err != nil {
			return &DirectoryCheckError{Path: cur, cause: err}
		}
		if !info.IsDir {
			return &DirectoryCheckError{Path: cur, cause: filesystem.ErrInvalidPath}
		}
		break
	}
	for i := len(missing) - 1; i >= 0; i-- {
		res, e := a.request(ctx, "MKCOL", missing[i], nil, nil)
		if e != nil {
			return e
		}
		res.Body.Close()
	}
	return nil
}
func (a *Adapter) remove(ctx context.Context, p string, dir bool) error {
	n, e := filesystem.NormalizePath(p)
	if e != nil || n == "" {
		return filesystem.ErrInvalidPath
	}
	info, e := a.Stat(ctx, n)
	if e != nil {
		return e
	}
	if info.IsDir != dir {
		return filesystem.ErrInvalidPath
	}
	res, e := a.request(ctx, "DELETE", n, nil, nil)
	if e != nil {
		return e
	}
	return res.Body.Close()
}
func (a *Adapter) Delete(ctx context.Context, p string) error          { return a.remove(ctx, p, false) }
func (a *Adapter) DeleteDirectory(ctx context.Context, p string) error { return a.remove(ctx, p, true) }
func (a *Adapter) transfer(ctx context.Context, method, src, dst string) error {
	s, e := filesystem.NormalizePath(src)
	if e != nil || s == "" {
		return filesystem.ErrInvalidPath
	}
	d, e := filesystem.NormalizePath(dst)
	if e != nil || d == "" {
		return filesystem.ErrInvalidPath
	}
	if e = a.ensureParent(ctx, d); e != nil {
		return e
	}
	target, e := a.target(d)
	if e != nil {
		return e
	}
	res, e := a.request(ctx, method, s, nil, map[string]string{"Destination": target, "Overwrite": "T"})
	if e != nil {
		return e
	}
	return res.Body.Close()
}
func (a *Adapter) Copy(ctx context.Context, s, d string) error { return a.transfer(ctx, "COPY", s, d) }
func (a *Adapter) Move(ctx context.Context, s, d string) error { return a.transfer(ctx, "MOVE", s, d) }

// davChild 将已验证的相对名称交给与 SMB、SFTP 相同的分页遍历器。
type davChild struct{ *filesystem.FileInfo }

func (f davChild) Name() string       { return f.Path }
func (f davChild) Size() int64        { return f.FileInfo.Size }
func (f davChild) ModTime() time.Time { return f.LastModified }
func (f davChild) IsDir() bool        { return f.FileInfo.IsDir }
func (f davChild) Mode() os.FileMode {
	if f.IsDir() {
		return os.ModeDir
	}
	return 0
}
func (f davChild) Sys() any { return nil }

func (a *Adapter) ListPage(ctx context.Context, p string, o filesystem.ListOptions) (filesystem.Page, error) {
	dir, err := filesystem.NormalizePath(p)
	if err != nil {
		return filesystem.Page{}, err
	}
	req, err := listing.New(o)
	if err != nil {
		return filesystem.Page{}, filesystem.ErrInvalidPath
	}
	return req.Read(ctx, dir, dir, func(parent string) ([]os.FileInfo, error) {
		return a.readDir(ctx, parent)
	})
}

// ScanTree 在一次扫描内复用各层 PROPFIND 的结果。
func (a *Adapter) ScanTree(ctx context.Context, p string) (filesystem.EntryIterator, error) {
	dir, err := filesystem.NormalizePath(p)
	if err != nil {
		return nil, err
	}
	return listing.ScanTree(dir, dir, a.readDir), nil
}

func (a *Adapter) readDir(ctx context.Context, parent string) ([]os.FileInfo, error) {
	items, err := a.propfind(ctx, parent, "1")
	if err != nil {
		return nil, err
	}
	prefix := parent
	if prefix != "" {
		prefix += "/"
	}
	// 游标只包含路径。必须在截取页面前排除重复键和不属于本层的成员。
	seen := make(map[string]struct{}, len(items))
	children := make([]os.FileInfo, 0, len(items))
	for i := range items {
		item := &items[i]
		if item.Path == parent {
			continue
		}
		name, ok := strings.CutPrefix(item.Path, prefix)
		if !ok || name == "" || strings.Contains(name, "/") {
			return nil, fmt.Errorf("webdav response contains unexpected path")
		}
		if _, exists := seen[name]; exists {
			return nil, fmt.Errorf("webdav response contains duplicate path")
		}
		seen[name] = struct{}{}
		item.Path = name
		children = append(children, davChild{item})
	}
	return children, nil
}
