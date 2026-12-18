package filesystem

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func TestNormalizePath(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
		err  error
	}{
		{name: "empty root", in: "", want: ""},
		{name: "simple", in: "avatars/user.png", want: "avatars/user.png"},
		{name: "absolute", in: "/etc/passwd", err: ErrInvalidPath},
		{name: "dot", in: "a/./b", err: ErrInvalidPath},
		{name: "dot dot", in: "a/../b", err: ErrInvalidPath},
		{name: "double slash", in: "a//b", err: ErrInvalidPath},
		{name: "nul", in: "a\x00b", err: ErrInvalidPath},
		{name: "backslash", in: `a\b`, err: ErrInvalidPath},
		{name: "drive backslash", in: `C:\Windows`, err: ErrInvalidPath},
		{name: "drive slash", in: "C:/Windows", err: ErrInvalidPath},
		{name: "unc", in: `\\server\share`, err: ErrInvalidPath},
		{name: "colon segment", in: "a:b", err: ErrInvalidPath},
		{name: "reserved", in: "CON", err: ErrInvalidPath},
		{name: "reserved extension", in: "aux.txt", err: ErrInvalidPath},
		{name: "unicode", in: "你好/文件.txt", want: "你好/文件.txt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizePath(tt.in)
			if tt.err != nil {
				if !errors.Is(err, tt.err) {
					t.Fatalf("expected %v, got %v", tt.err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizePath: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func FuzzNormalizePath(f *testing.F) {
	for _, seed := range []string{"a.txt", "../x", "/x", `C:\Windows`, "你好.txt", "a%2Fb", "CON"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, p string) {
		checkPathContract(t, p)
	})
}

// Independent contract for path components, including the historical
// handling of trailing spaces before the first extension.
func validComponent(part string) bool {
	if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\:") || strings.IndexFunc(part, unicode.IsControl) >= 0 {
		return false
	}
	stem := strings.TrimRight(strings.SplitN(part, ".", 2)[0], " ")
	return !deviceName.MatchString(strings.ToUpper(stem))
}

var deviceName = regexp.MustCompile("^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])$")

func checkPathContract(t *testing.T, p string) {
	t.Helper()
	valid := p == "" || allPathComponentsValid(p)
	got, err := NormalizePath(p)
	if valid {
		if err != nil || got != p || (p != "" && path.Clean(p) != p) {
			t.Fatalf("valid path %q changed to %q, err=%v", p, got, err)
		}
	} else if got != "" || !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("invalid path %q accepted: %q, err=%v", p, got, err)
	}
}

func allPathComponentsValid(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if !validComponent(part) {
			return false
		}
	}
	return true
}

func TestPathComponentProduct(t *testing.T) {
	parts := []string{"", ".", "..", "..a", "普通文件", "a:b", "a\x7f", "a\u0085", "a\\b", "a\x00", "\xff", ".profile", "a. ", "x "}
	for _, base := range []string{"con", "pRn", "Aux", "nul", "com", "LpT"} {
		for _, suffix := range []string{"", "0", "1", "9", "10", "¹", "1 .txt", "  .ext", "x.txt"} {
			parts = append(parts, base+suffix)
		}
	}
	for _, a := range parts {
		checkPathContract(t, a)
		for _, b := range parts {
			checkPathContract(t, a+"/"+b)
		}
	}
}

func BenchmarkNormalizePath(b *testing.B) {
	for _, p := range []string{"uploads/2026/12/report-000123.txt", "项目/图像/原始文件.png", "dir/sub/a.txt", strings.Repeat("directory/", 32) + "photo.jpg"} {
		b.Run(fmt.Sprintf("bytes-%d", len(p)), func(b *testing.B) {
			for b.Loop() {
				if got, err := NormalizePath(p); err != nil || got != p {
					b.Fatal(err)
				}
			}
		})
	}
}
