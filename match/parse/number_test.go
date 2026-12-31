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
		{"52 v01.cbz", "52", "1", false},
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
		{"Batman 12 2016.cbz", "Batman", "12", true},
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

// One table for the list (ReadNumber) and the matcher (ParseFileIn).
func TestListAndMatcherReadTheSameNumber(t *testing.T) {
	for _, c := range []struct{ file, folder, want, series string }{
		{"Saga 001.cbz", "Saga (2012)", "1", "Saga"},
		{"Saga 1.cbz", "Saga", "1", "Saga"},
		{"Saga #1.cbz", "Saga", "1", "Saga"},
		{"Saga # 1.cbz", "Saga", "1", "Saga"},
		{"Saga 001 (2012) (Digital) (Zone-Empire).cbz", "Saga (2012)", "1", "Saga"},
		{"Saga 012.5 (2013).cbz", "Saga", "12.5", "Saga"},
		{"Saga 0.cbz", "Saga", "0", "Saga"},
		{"Saga 000.cbz", "Saga", "0", "Saga"},
		{"001.cbz", "Saga", "1", ""},
		{"Watchmen.cbz", "Watchmen", "", "Watchmen"},
		{"Action Comics 1000.cbz", "Action Comics", "1000", "Action Comics"},
		{"Saga 001-006.cbz", "Saga", "", "Saga 001-006"},
		{"Saga 1-6.cbz", "Saga", "", "Saga 1-6"},
		// Volumes.
		{"Saga Vol 1.cbz", "Saga", "1", "Saga"},
		{"Saga Vol. 1.cbz", "Saga", "1", "Saga"},
		{"Saga Volume 10.cbz", "Saga", "10", "Saga"},
		{"Saga v02.cbz", "Saga", "2", "Saga"},
		{"Saga v02 (2013) (digital).cbz", "Saga (2012)", "2", "Saga"},
		{"100 Bullets v05.cbz", "100 Bullets", "5", "100 Bullets"},
		{"52 v01.cbz", "52", "1", "52"},
		{"Area 51 v01.cbz", "Area 51", "1", "Area 51"},
		{"Invincible v02 Eight Is Enough.cbz", "Invincible", "2", "Invincible Eight Is Enough"},
		{"Black Science v01 001-006.cbz", "Black Science", "1", "Black Science 001-006"},
		{"DMZ v05 Book 3 Notes.cbz", "DMZ", "5", "DMZ Book 3 Notes"},
		{"Batman Vol 1 The Court of Owls 2012.cbz", "Batman", "1", "Batman The Court of Owls 2012"},
		{"Fall of X V2024.cbz", "Fall of X", "", "Fall of X"},
		// An issue of a volume.
		{"Batman v2 755.cbz", "Batman", "755", "Batman"},
		{"Avengers V2024 169.cbz", "Avengers", "169", "Avengers"},
		{"Batman 024 v2.cbz", "Batman", "24", "Batman"},
		{"Naruto v01 c003.cbz", "Naruto", "3", "Naruto"},
		// So many.
		{"Wolverine 1 of 4.cbz", "Wolverine", "1", "Wolverine"},
		{"Wolverine 01 of 04.cbz", "Wolverine", "1", "Wolverine"},
		{"Wolverine 1 of 4 (1982).cbz", "Wolverine (1982)", "1", "Wolverine"},
		{"Wolverine 01 (of 04) (1982).cbz", "Wolverine (1982)", "1", "Wolverine"},
		{"Wolverine (1 of 4).cbz", "Wolverine", "1", "Wolverine"},
		{"Wolverine 1 of 4 - Prologue.cbz", "Wolverine", "1", "Wolverine"},
		{"100 Bullets 3 of 100.cbz", "100 Bullets", "3", "100 Bullets"},
		// The title comes after the number.
		{"Batman 024 Every Epilogue Part 2.cbz", "Batman", "24", "Batman"},
		{"Batman 024 Every Epilogue Part 02.cbz", "Batman", "24", "Batman"},
		{"Batman 24 Every Epilogue Part 2.cbz", "Batman", "24", "Batman"},
		{"Batman 024 - Every Epilogue.cbz", "Batman (2016)", "24", "Batman"},
		{"Batman 125 - Part 2.cbz", "Batman", "125", "Batman"},
		{"Batman #24 Every Epilogue 2.cbz", "Batman", "24", "Batman"},
		{"Batman 3 Jokers.cbz", "Batman", "3", "Batman"},
		{"The Sandman 008 The Sound of Her Wings.cbz", "The Sandman (1989)", "8", "The Sandman"},
		{"Batman 12 2016.cbz", "Batman", "12", "Batman"},
		// Numbers in the title.
		{"100 Bullets 001.cbz", "100 Bullets", "1", "100 Bullets"},
		{"100 Bullets 12.cbz", "100 Bullets (1999)", "12", "100 Bullets"},
		{"100 Bullets 12 The Pitch.cbz", "100 Bullets", "12", "100 Bullets"},
		{"100 Bullets - First Shot.cbz", "100 Bullets", "", "100 Bullets - First Shot"},
		{"52 001.cbz", "52", "1", "52"},
		{"52 52.cbz", "52", "52", "52"},
		{"300.cbz", "300", "", "300"},
		{"Blade Runner 2049 03.cbz", "Blade Runner 2049", "3", "Blade Runner 2049"},
		{"Blade Runner 2049.cbz", "Blade Runner 2049", "", "Blade Runner 2049"},
		{"Spider-Man 2099 7.cbz", "Spider-Man 2099 (1992)", "7", "Spider-Man 2099"},
		{"James Bond 007 012.cbz", "James Bond 007", "12", "James Bond 007"},
		{"2000 AD 1950.cbz", "2000 AD", "1950", "2000 AD"},
		// Other ways to write it.
		{"Batman 001.cbz", "Batman 001", "1", "Batman"},
		{"wolverine_002.cbz", "Wolverine", "2", "wolverine"},
		{"AbsBat-15.cbz", "Absolute Batman", "15", "AbsBat-15"},
		{"Batman Annual 003 (2019).cbz", "Batman (2016)", "3", "Batman Annual"},
		{"Astérix 04 Gladiateur.cbz", "Astérix", "4", "Astérix"},
		{"ナルト 012.cbz", "ナルト", "12", "ナルト"},
		// Underscores and dots for spaces (tasks 78 and 79).
		{"Wolverine.003.cbz", "Wolverine", "3", "Wolverine"},
		{"Amazing_Spider-Man_#12_(1964).cbz", "Amazing Spider-Man", "12", "Amazing Spider-Man"},
		{"100_Bullets_001.cbz", "100 Bullets", "1", "100 Bullets"},
		{"Saga.001.2012.Digital.cbz", "Saga", "1", "Saga"},
		{"Saga.001.(2012).(Digital).cbz", "Saga", "1", "Saga"},
		{"Saga 001.2012.cbz", "Saga", "1", "Saga"},
		{"Saga.v02.2013.Digital.cbz", "Saga", "2", "Saga"},
		{"Batman.12.1.cbz", "Batman", "12.1", "Batman"},
		{"Batman.2017.01.cbz", "Batman", "1", "Batman 2017"},
		{"S.H.I.E.L.D.001.cbz", "S.H.I.E.L.D.", "1", "S.H.I.E.L.D"},
		{"What.If...001.cbz", "What If...", "1", "What If"},
		{"What If... 001.cbz", "What If...", "1", "What If..."},
		// A date or a year after the number (task 80).
		{"Batman 025 2017.cbz", "Batman", "25", "Batman"},
		{"Batman 25 2017.cbz", "Batman", "25", "Batman"},
		{"Batman 25 - 2017.cbz", "Batman", "25", "Batman"},
		{"Batman 025 2017-06-07.cbz", "Batman", "25", "Batman"},
		{"Batman_025_2017_06_07.cbz", "Batman", "25", "Batman"},
		{"Batman 25 07.06.2017.cbz", "Batman", "25", "Batman"},
		{"Batman 25 20170607.cbz", "Batman", "25", "Batman"},
		{"2017-06-07 Batman 025.cbz", "Batman", "25", "Batman"},
		{"Action Comics 1000 2018.cbz", "Action Comics", "1000", "Action Comics"},
		{"Batman 3 of 6 2017.cbz", "Batman", "3", "Batman"},
		{"Batman 2017.cbz", "Batman", "2017", "Batman"}, // 2000 AD has such numbers
		{"Spider-Man 2099 2015.cbz", "Spider-Man", "", "Spider-Man 2099 2015"},
		{"Blade Runner 2049 001 2019.cbz", "Blade Runner 2049", "1", "Blade Runner 2049"},
		// A chapter of a volume (task 81).
		{"Naruto_v01_c003.cbz", "Naruto", "3", "Naruto"},
		{"Naruto v01c003.cbz", "Naruto", "3", "Naruto"},
		{"[Viz] Naruto - v01 - c003.cbz", "Naruto", "3", "Naruto"},
		{"Naruto Volume 1 Chapter 3.cbz", "Naruto", "3", "Naruto"},
		{"Naruto - c003 (v01) [Viz].cbz", "Naruto", "3", "Naruto"},
		{"Naruto Ch. 700.5.cbz", "Naruto", "700.5", "Naruto"},
		// European albums (task 82).
		{"Asterix 01 Asterix the Gaul.cbz", "Asterix", "1", "Asterix"},
		{"Asterix - 01 - Asterix the Gaul.cbz", "Asterix", "1", "Asterix"},
		{"Asterix 12 - Asterix at the Olympic Games.cbz", "Asterix", "12", "Asterix"},
		{"Asterix - T01 - Asterix le Gaulois.cbz", "Asterix", "1", "Asterix"},
		{"Asterix Tome 1 Asterix le Gaulois.cbz", "Asterix", "1", "Asterix"},
		{"Asterix Band 01 - Asterix der Gallier.cbz", "Asterix", "1", "Asterix"},
		{"The Band 3.cbz", "The Band", "3", "The Band"},
	} {
		list := ReadNumber(c.file, c.folder)
		f := ParseFileIn(c.file, c.folder)
		if got := NormalizeNumber(f.Number); list.Value != c.want || got != c.want {
			t.Errorf("%q in %q: list %q, matcher %q, want %q", c.file, c.folder, list.Value, got, c.want)
		}
		if f.Series != c.series {
			t.Errorf("%q in %q: series %q, want %q", c.file, c.folder, f.Series, c.series)
		}
		if list.Volume != f.IsCollection {
			t.Errorf("%q: volume %v, collection %v", c.file, list.Volume, f.IsCollection)
		}
	}
}

// Without the folder, a number in the middle that may be the title's doesn't count.
func TestParseFileAlone(t *testing.T) {
	for _, c := range []struct{ file, number, series string }{
		{"Wolverine 1 of 4.cbz", "1", "Wolverine"},
		{"Batman 024 Every Epilogue Part 2.cbz", "024", "Batman"},
		{"Batman 125 - Failsafe.cbz", "125", "Batman"},
		{"Saga #7 Home.cbz", "7", "Saga"},
		{"100 Bullets - First Shot.cbz", "", "100 Bullets - First Shot"},
		{"100 Bullets 001.cbz", "001", "100 Bullets"},
		{"Batman 8AU.cbz", "8AU", "Batman"},
		{"300.cbz", "300", ""},
		{"wolverine_002.cbz", "002", "wolverine"},
		{"Wolverine.003.cbz", "003", "Wolverine"},
		{"Saga.001.2012.Digital.cbz", "001", "Saga"},
		{"Batman 25 2017.cbz", "25", "Batman"},
		{"Batman 25 - 2017-06-07.cbz", "25", "Batman"},
		{"Naruto c003.cbz", "003", "Naruto"},
		{"Asterix - 1 - Asterix the Gaul.cbz", "1", "Asterix"},
		{"Asterix - T01 - Asterix le Gaulois.cbz", "01", "Asterix"},
	} {
		if f := ParseFile(c.file); f.Number != c.number || f.Series != c.series {
			t.Errorf("ParseFile(%q) = %q, %q; want %q, %q", c.file, f.Number, f.Series, c.number, c.series)
		}
	}
}

func TestYearsOutsideBrackets(t *testing.T) {
	for file, want := range map[string]int{
		"Saga.001.2012.Digital.cbz": 2012, "Batman 025 2017.cbz": 2017, "Batman 025 2017-06-07.cbz": 2017,
		"Batman 025 (2017-06-07).cbz": 2017, "Batman 025 2017 (2018).cbz": 2018, "Batman 2017.cbz": 0, "Blade Runner 2049.cbz": 0,
	} {
		if f := ParseFile(file); f.Year != want {
			t.Errorf("%q: year %d, want %d", file, f.Year, want)
		}
	}
}
