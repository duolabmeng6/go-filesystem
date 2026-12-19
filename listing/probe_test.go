package listing

import (
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"
	"time"
)

type probeInfo struct {
	name  string
	index int64
}

func (p probeInfo) Name() string       { return p.name }
func (p probeInfo) Size() int64        { return p.index }
func (p probeInfo) IsDir() bool        { return false }
func (p probeInfo) Mode() os.FileMode  { return 0 }
func (p probeInfo) ModTime() time.Time { return time.Time{} }
func (p probeInfo) Sys() any           { return nil }

func TestProbeMatchesStableSort(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for n := 0; n < 256; n++ {
		list := make([]os.FileInfo, n)
		for i := range list {
			list[i] = probeInfo{fmt.Sprintf("甲%02d", r.IntN(64)), int64(i)}
		}
		want := slices.Clone(list)
		slices.SortStableFunc(want, compareName)
		for _, cursor := range []string{"", "甲30", "甲62", "甲63", "0", "乙"} {
			page, err := (Request{limit: 1, cursor: cursor}).Read(t.Context(), ".", "", func(string) ([]os.FileInfo, error) { return slices.Clone(list), nil })
			if err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(want, func(f os.FileInfo) bool { return f.Name() > cursor })
			if i < 0 {
				if len(page.Items) != 0 || page.NextCursor != "" {
					t.Fatal(page)
				}
				continue
			}
			next := ""
			if i+1 < len(want) {
				next = base64.RawURLEncoding.EncodeToString([]byte(want[i].Name()))
			}
			if len(page.Items) != 1 || page.Items[0].Path != want[i].Name() || page.Items[0].Size != want[i].Size() || page.NextCursor != next {
				t.Fatalf("n=%d cursor=%q got %+v want %+v next=%q", n, cursor, page, want[i], next)
			}
		}
	}
}

func BenchmarkProbe(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 2))
	list := make([]os.FileInfo, 10000)
	for i, j := range r.Perm(len(list)) {
		list[i] = probeInfo{fmt.Sprintf("item-%05d", j), int64(i)}
	}
	buf := make([]os.FileInfo, len(list))
	for b.Loop() {
		page, err := (Request{limit: 1}).Read(b.Context(), ".", "", func(string) ([]os.FileInfo, error) { copy(buf, list); return buf, nil })
		if err != nil || len(page.Items) != 1 || page.Items[0].Path != "item-00000" || page.NextCursor == "" {
			b.Fatal(page, err)
		}
	}
}
