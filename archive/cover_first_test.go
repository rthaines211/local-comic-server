package archive

import (
	"math/rand"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"testing"
)

func TestCoverGoesFirst(t *testing.T) {
	for _, want := range [][]string{
		{"cover.jpg", "001.jpg", "002.jpg", "back cover.jpg"},
		{"Cover.JPG", "page 01.jpg"},
		{"front_cover.png", "001.jpg"},
		{"Saga 001 - Cover.jpg", "Saga 001 - 001.jpg", "Saga 001 - 002.jpg"},
		{"Saga 001/cover.jpg", "Saga 001/001.jpg"},
		{`Saga\cover.jpg`, `Saga\001.jpg`},
		{"cover.jpg", "Absolute/001.jpg", "Absolute/002.jpg"},
		// Each chapter keeps its own.
		{"ch 1/cover.jpg", "ch 1/1.jpg", "ch 1/2.jpg", "ch 2/cover.jpg", "ch 2/1.jpg", "ch 10/1.jpg"},
		// These stay where their names put them.
		{"001.jpg", "002 cover.jpg", "003.jpg"},
		{"001.jpg", "discover.jpg"},
		{"001.jpg", "inside cover.jpg", "variant cover.jpg"},
		{"001.jpg", "cover b.jpg"},
		{"cover/001.jpg", "cover/002.jpg"},
	} {
		got := slices.Clone(want)
		for range 5 {
			rand.Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
			sort.Slice(got, func(i, j int) bool { return PageLess(got[i], got[j]) })
			if !slices.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		}
	}
}

func TestCoverMaps(t *testing.T) {
	names := []string{"001.jpg", "__MACOSX/._001.jpg", "002.jpg", "cover.jpg"}
	if got := CoverPageMap(names); !reflect.DeepEqual(got, []int{1, 2, 0}) {
		t.Errorf("CoverPageMap = %v", got)
	}
	// 001, 002, junk, cover before; "_" sorts ahead of "c".
	if got := JunkPageMap(names); !reflect.DeepEqual(got, []int{1, 2, -1, 0}) {
		t.Errorf("JunkPageMap = %v", got)
	}
	if got := CoverPageMap([]string{"001.jpg", "back cover.jpg"}); got != nil {
		t.Errorf("nothing moves, got %v", got)
	}
}

func TestCoverFirstInEveryFormat(t *testing.T) {
	SetCBRCacheDir(t.TempDir())
	defer SetCBRCacheDir("")
	p := filepath.Join(t.TempDir(), "a.cbz")
	writeZip(t, p, "001.jpg", "002.jpg", "cover.jpg")
	r, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := r.PageNames(); got[0] != "cover.jpg" {
		t.Errorf("cbz: %v", got)
	}
	// A zip called .cbr is unpacked like a RAR.
	p = filepath.Join(t.TempDir(), "a.cbr")
	writeZip(t, p, "001.jpg", "002.png", "cover.gif")
	c, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, kind, err := c.PageAt(0); err != nil || kind != "image/gif" {
		t.Errorf("cbr: first page is %s, %v", kind, err)
	}
	if m, err := OldPageMap(p); err != nil || !reflect.DeepEqual(m, []int{1, 2, 0}) {
		t.Errorf("OldPageMap = %v, %v", m, err)
	}
}
