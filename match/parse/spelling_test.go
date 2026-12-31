package parse

import (
	"slices"
	"testing"
)

func TestOtherSpellings(t *testing.T) {
	for title, want := range map[string][]string{
		"Saga": nil, "100 Bullets": nil, "Batman 66": nil, "1st Issue": nil, "Blade Runner 2049": nil,
		"2000AD": {"2000 AD"}, "2000 AD": {"2000AD"}, "X23": {"X 23"}, "X-23": {"X23"},
		"Astérix": {"asterix"}, "Batman & Robin": {"Batman and Robin"},
	} {
		if got := OtherSpellings(title); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", title, got, want)
		}
	}
}
