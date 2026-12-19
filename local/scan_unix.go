//go:build darwin || linux

package local

import (
	"os"
	"time"

	"github.com/duolabmeng6/go-filesystem"
	"golang.org/x/sys/unix"
)

func (a *Adapter) openScanDirectory(parent string) (*os.File, error) {
	dir, err := a.targetPath(parent)
	if err != nil {
		return nil, err
	}
	fd, err := openScanFD(dir)
	for err == unix.EINTR {
		fd, err = openScanFD(dir)
	}
	if err == unix.ELOOP || err == unix.ENOTDIR {
		return nil, filesystem.ErrInvalidPath
	}
	if err != nil {
		return nil, mapLocalError(err)
	}
	return os.NewFile(uintptr(fd), dir), nil
}

// 仅在 walker 内使用。返回的目录项只需要名称、文件类型、大小和修改时间。
type scanInfo struct {
	name     string
	size     int64
	mode     os.FileMode
	modified time.Time
}

func (i *scanInfo) Name() string       { return i.name }
func (i *scanInfo) Size() int64        { return i.size }
func (i *scanInfo) Mode() os.FileMode  { return i.mode }
func (i *scanInfo) IsDir() bool        { return i.mode.IsDir() }
func (i *scanInfo) ModTime() time.Time { return i.modified }
func (i *scanInfo) Sys() any           { return nil }

func scanItem(dir *os.File, name string) (os.FileInfo, error) {
	var st unix.Stat_t
	var err error
	for {
		err = unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if err != unix.EINTR {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	mode := os.FileMode(st.Mode & 0777)
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		mode |= os.ModeDir
	case unix.S_IFLNK:
		mode |= os.ModeSymlink
	}
	return &scanInfo{name, st.Size, mode, time.Unix(st.Mtim.Unix())}, nil
}
