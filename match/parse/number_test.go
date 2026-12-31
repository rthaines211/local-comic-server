package parse

import "testing"

func TestIssueNumber(t *testing.T) {
	for _, c := range []struct {
		file, series, want string
		sure               bool
	}{
		// The title has a number.
		{"100 Bullets 001.cbz", "100 Bullets", "1", true},
		{"100 Bullets 001 (1999) (digital).cbz", "100 Bullets (1999)", "1", true},
		{"100 Bullets 12.cbz", "100 Bullets", "12", true},
		{"100 Bullets 100.cbz", "100 Bullets", "100", true},
		{"100_Bullets_005.cbz", "100 Bullets", "5", true},
		{"52 001.cbz", "52", "1", true},
		{"52 52.cbz", "52 (2006)", "52", true},
		{"52 v01.cbz", "52", "", false},
		{"Blade Runner 2049 03.cbz", "Blade Runner 2049", "3", true},
		{"Blade Runner 2049 #3.cbz", "", "3", true},
		{"Spider-Man 2099 7.cbz", "Spider-Man 2099 (1992)", "7", true},
		{"300.cbz", "300", "", false}, // the book, not issue 300
		{"Blade Runner 2049.cbz", "Blade Runner 2049", "", false},
		{"100 Bullets - First Shot, Last Call.cbz", "100 Bullets", "", false},
		// The same, in a folder that doesn't say so.
		{"100 Bullets 001.cbz", "Downloads", "1", true},
		{"52 001.cbz", "", "1", true},
		{"100 Bullets 12.cbz", "", "12", false},
		// Several numbers.
		{"Batman 024 Every Epilogue Part 2.cbz", "Batman", "24", true},
		{"Batman 125 - Part 2.cbz", "Batman", "125", false},
		{"Batman 3 of 6.cbz", "Batman", "3", true},
		{"Batman 12 2016.cbz", "Batman", "", false},
		{"Saga 01-06.cbz", "Saga", "", false},
		// As before.
		{"Saga 004.cbz", "Saga", "4", true},
		{"004.cbz", "Saga", "4", true},
		{"Batman v2 755.cbz", "Batman", "755", true},
		{"Saga 012.5 (2013).cbz", "Saga", "12.5", true},
		{"Saga 0.cbz", "Saga", "0", true},
		{"Watchmen.cbz", "Watchmen", "", false},
		{"Batman 001.cbz", "Batman 001", "1", true}, // a folder of one issue
	} {
		if got, sure := IssueNumber(c.file, c.series); got != c.want || (got != "" && sure != c.sure) {
			t.Errorf("IssueNumber(%q, %q) = %q, %v; want %q, %v", c.file, c.series, got, sure, c.want, c.sure)
		}
	}
}
