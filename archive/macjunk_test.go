package archive

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestIsMacJunk(t *testing.T) {
	for name, want := range map[string]bool{
		"__MACOSX/Saga 001/._01.jpg":  true,
		`__MACOSX\Saga 001\._01.jpg`:  true,
		"Saga 001/__MACOSX/01.jpg":    true,
		"._01.jpg":                    true,
		"Saga 001/._01.jpg":           true,
		"Saga 001/01.jpg":             false,
		"Saga 001/_01.jpg":            false,
		"Saga 001/.01.jpg":            false,
		"._Saga/01.jpg":               false,
		"MACOSX/01.jpg":               false,
		"What If... 001/...01._2.jpg": false,
	} {
		if got := isMacJunk(name); got != want {
			t.Errorf("isMacJunk(%q) = %v", name, got)
		}
	}
}

// As Finder's Compress makes it.
func TestCBZWithoutMacJunk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.cbz")
	writeZip(t, path, "Saga 001/01.jpg", "__MACOSX/Saga 001/._01.jpg", "Saga 001/02.jpg",
		"__MACOSX/Saga 001/._02.jpg", "Saga 001/.DS_Store", "__MACOSX/Saga 001/._.DS_Store")
	r, err := OpenCBZ(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, want := r.PageNames(), []string{"Saga 001/01.jpg", "Saga 001/02.jpg"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pages = %v", got)
	}
}

func TestJunkPageMap(t *testing.T) {
	for _, c := range []struct {
		names []string
		order []int // from byte order
		junk  []int // from natural order
	}{
		// "_" is after "S" but before "s": the junk was last, then first.
		{[]string{"S/1.jpg", "S/2.jpg", "__MACOSX/S/._1.jpg", "__MACOSX/S/._2.jpg"}, []int{0, 1, -2, -2}, []int{-1, -1, 0, 1}},
		{[]string{"S/2.jpg", "S/10.jpg", "S/._2.jpg"}, []int{-2, 1, 0}, []int{-1, 0, 1}},
		{[]string{"1.jpg", "2.jpg"}, nil, nil},
		{[]string{"._1.jpg"}, nil, nil},
	} {
		if got := PageOrderMap(c.names); !reflect.DeepEqual(got, c.order) {
			t.Errorf("PageOrderMap(%v) = %v, want %v", c.names, got, c.order)
		}
		if got := JunkPageMap(c.names); !reflect.DeepEqual(got, c.junk) {
			t.Errorf("JunkPageMap(%v) = %v, want %v", c.names, got, c.junk)
		}
	}
}
