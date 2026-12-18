package partlist

import (
	"slices"
	"testing"
)

// Enumerate sparse, reversed, duplicate and overlapping pages. The reference
// checks membership independently of the order in which each page arrived.
func TestPageBoundaries(t *testing.T) {
	decode := func(n int) part { return part{PartNumber: n, ETag: "tag"} }
	for _, a := range []int{1, 3, 9999} {
		for _, b := range []int{1, 2, 9998} {
			for _, c := range []int{1, 4, 9999, 10000} {
				for _, d := range []int{2, 3, 5, 10000} {
					marker := max(a, b)
					parts, err := AppendPage(nil, []int{a, b}, 0, marker, true, decode)
					if err == nil {
						parts, err = AppendPage(parts, []int{c, d}, marker, 0, false, decode)
					}
					valid := a != b && c != d && min(c, d) > marker
					want := []part{decode(min(a, b)), decode(marker), decode(min(c, d)), decode(max(c, d))}
					if valid && (err != nil || !slices.Equal(parts, want)) || !valid && (err == nil || parts != nil) {
						t.Fatalf("pages [%d,%d] [%d,%d]: %v %v", a, b, c, d, parts, err)
					}
				}
			}
		}
	}
}

func TestPartCountBound(t *testing.T) {
	full := make([]part, MaxParts)
	for i := range full {
		full[i] = part{PartNumber: i + 1, ETag: "ok"}
	}
	if got, err := Manifest(full, true); err != nil || &got[0] != &full[0] {
		t.Fatal("ordered manifest should not need a copy", err)
	}
	if got, err := Manifest(append(full, full[0]), true); err == nil || got != nil {
		t.Fatal("oversized manifest accepted")
	}
	if got, err := AppendPage(full, full[:1], MaxParts, 0, false, func(p part) part { return p }); err == nil || got != nil {
		t.Fatal("oversized page accepted")
	}
}
