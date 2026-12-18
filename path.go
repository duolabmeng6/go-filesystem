package filesystem

import (
	"fmt"
	"strings"
	"unicode"
)

func NormalizePath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%w: absolute paths are not allowed", ErrInvalidPath)
	}
	if strings.Contains(p, "\\") {
		return "", fmt.Errorf("%w: backslash is not allowed", ErrInvalidPath)
	}
	for _, r := range p {
		if r == 0 || unicode.IsControl(r) {
			return "", fmt.Errorf("%w: control characters are not allowed", ErrInvalidPath)
		}
	}
	for segment := range strings.SplitSeq(p, "/") {
		if segment == "" {
			return "", fmt.Errorf("%w: empty path segment", ErrInvalidPath)
		}
		if segment == "." || segment == ".." {
			return "", fmt.Errorf("%w: dot segments are not allowed", ErrInvalidPath)
		}
		if strings.Contains(segment, ":") {
			return "", fmt.Errorf("%w: colon is not allowed in path segments", ErrInvalidPath)
		}
		if isWindowsReservedName(segment) {
			return "", fmt.Errorf("%w: reserved Windows name %q", ErrInvalidPath, segment)
		}
	}
	// Empty and dot segments were rejected above, so cleaning cannot change p.
	return p, nil
}

func normalizeNonEmptyPath(p string) (string, error) {
	normalized, err := NormalizePath(p)
	if err != nil {
		return "", err
	}
	if normalized == "" {
		return "", fmt.Errorf("%w: path must not be empty", ErrInvalidPath)
	}
	return normalized, nil
}

func isWindowsReservedName(segment string) bool {
	stem, _, _ := strings.Cut(segment, ".")
	stem = strings.TrimRight(stem, " ")
	// Only three or four ASCII letters/digits can match after Unicode
	// uppercasing. Avoid allocating an uppercase copy of every component.
	var name [4]byte
	n := 0
	for _, r := range stem {
		if n == len(name) {
			return false
		}
		upper := unicode.ToUpper(r)
		if upper > unicode.MaxASCII {
			return false
		}
		name[n] = byte(upper)
		n++
	}
	switch string(name[:n]) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	return n == 4 && name[3] >= '1' && name[3] <= '9' && (string(name[:3]) == "COM" || string(name[:3]) == "LPT")
}
