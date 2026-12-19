package local

import (
	"strings"

	"golang.org/x/sys/unix"
)

func openScanFD(dir string) (int, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, dir, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if err == unix.ENOSYS || err == unix.EPERM {
		return openScanSegments(dir)
	}
	return fd, err
}

// 旧内核或容器禁用 openat2 时，逐段固定绝对路径，不要求祖先目录可读。
func openScanSegments(dir string) (int, error) {
	const flags = unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open("/", flags|unix.O_PATH, 0)
	if err != nil {
		return -1, err
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(dir, "/"), "/") {
		if part == "" {
			break
		}
		next, err := unix.Openat(fd, part, flags|unix.O_PATH, 0)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	defer unix.Close(fd)
	return unix.Openat(fd, ".", flags|unix.O_RDONLY, 0)
}
