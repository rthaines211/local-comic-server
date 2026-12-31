package parse

import "testing"

// Numbers that aren't just digits, for the list (ReadNumber) and the matcher.
func TestUnusualNumbers(t *testing.T) {
	for _, c := range []struct{ file, folder, want, series string }{
		// Minus one (task 115).
		{"Uncanny X-Men #-1.cbz", "Uncanny X-Men", "-1", "Uncanny X-Men"},
		{"Uncanny X-Men -1.cbz", "Uncanny X-Men", "-1", "Uncanny X-Men"},
		{"Uncanny X-Men -1 (1997).cbz", "Uncanny X-Men (1981)", "-1", "Uncanny X-Men"},
		{"Uncanny X-Men -001 (1997) (Digital).cbz", "Uncanny X-Men", "-1", "Uncanny X-Men"},
		{"Uncanny_X-Men_-1.cbz", "Uncanny X-Men", "-1", "Uncanny X-Men"},
		{"Uncanny X-Men −1.cbz", "Uncanny X-Men", "-1", "Uncanny X-Men"},
		{"Wolverine Minus One.cbz", "Wolverine", "-1", "Wolverine"},
		{"Wolverine Minus 1 (1997).cbz", "Wolverine", "-1", "Wolverine"},
		{"-1.cbz", "Uncanny X-Men", "-1", ""},
		{"Batman - 1.cbz", "Batman", "1", "Batman -"},
		{"Batman - 001.cbz", "Batman", "1", "Batman -"},
		{"Batman -001 (2016).cbz", "Batman", "1", "Batman -001"},
		{"Batman -12.cbz", "Batman", "12", "Batman -12"},
		{"Batman-1.cbz", "Batman", "1", "Batman-1"},
		// Half.
		{"Witchblade ½.cbz", "Witchblade", "½", "Witchblade"},
		{"Witchblade #½ (1998).cbz", "Witchblade", "½", "Witchblade"},
		{"Witchblade 1½.cbz", "Witchblade", "1½", "Witchblade"},
		{"Witchblade 1⁄2.cbz", "Witchblade", "½", "Witchblade"},
		{"Witchblade 0.5.cbz", "Witchblade", "0.5", "Witchblade"},
		{"½.cbz", "Witchblade", "½", ""},
		// One million.
		{"Superman 1000000.cbz", "Superman", "1000000", "Superman"},
		{"Superman 1,000,000.cbz", "Superman", "1000000", "Superman"},
		{"Superman #1,000,000 (1998).cbz", "Superman", "1000000", "Superman"},
		{"Superman 1000000 (1998) (c2c).cbz", "DC One Million", "1000000", "Superman"},
		{"Action Comics #1,000.cbz", "Action Comics", "1000", "Action Comics"},
		{"Action Comics 1,000 (2018).cbz", "Action Comics", "1000", "Action Comics"},
		// Letters (task 116).
		{"Batman 1A.cbz", "Batman", "1A", "Batman"},
		{"Batman 001A (2016).cbz", "Batman", "1A", "Batman"},
		{"Batman 001b.cbz", "Batman", "1b", "Batman"},
		{"Batman #1B Variant.cbz", "Batman", "1B", "Batman"},
		{"Batman 001A - Variant Cover.cbz", "Batman", "1A", "Batman"},
		{"Fearless Defenders 004AU.cbz", "Fearless Defenders", "4AU", "Fearless Defenders"},
		{"Avengers Assemble 18.HU.cbz", "Avengers Assemble", "18.HU", "Avengers Assemble"},
		{"Avengers Assemble 018.HU (2013).cbz", "Avengers Assemble", "18.HU", "Avengers Assemble"},
		{"Avengers.Assemble.018.HU.2013.Digital.cbz", "Avengers Assemble", "18.HU", "Avengers Assemble"},
		{"Amazing Spider-Man 001.MU.cbz", "Amazing Spider-Man", "1.MU", "Amazing Spider-Man"},
		{"Avengers 024.NOW.cbz", "Avengers", "24.NOW", "Avengers"},
		{"Batman 000A.cbz", "Batman", "0A", "Batman"},
		{"Batman 001A 2016.cbz", "Batman", "1A", "Batman"},
		{"1A.cbz", "Batman", "1A", ""},
		// Letters that are something else.
		{"Batman 3D 001.cbz", "Batman 3D", "1", "Batman 3D"},
		{"Batman 1st Issue.cbz", "Batman", "1", "Batman"},
		{"X-Men 90s 003.cbz", "X-Men 90s", "3", "X-Men 90s"},
		{"2000AD 1234.cbz", "2000AD", "1234", "2000AD"},
		{"Saga.001.HC.cbz", "Saga", "1", "Saga"},
		{"Apartment 3B.cbz", "Apartment 3B", "", "Apartment 3B"},
		// Japanese, Chinese and Korean (task 117).
		{"第01巻.cbz", "Naruto", "1", ""},
		{"ナルト 第01巻.cbz", "ナルト", "1", "ナルト"},
		{"ナルト第02巻.cbz", "ナルト", "2", "ナルト"},
		{"[岸本斉史] NARUTO -ナルト- 第０３巻.cbz", "NARUTO -ナルト-", "3", "NARUTO -ナルト-"},
		{"ナルト 3巻.cbz", "ナルト", "3", "ナルト"},
		{"火影忍者 第12卷.cbz", "火影忍者", "12", "火影忍者"},
		{"나루토 5권.cbz", "나루토", "5", "나루토"},
		{"ナルト 第003話.cbz", "ナルト", "3", "ナルト"},
		{"ナルト 第01巻 第003話.cbz", "ナルト", "3", "ナルト"},
		{"ナルト 第01-05巻.cbz", "ナルト", "", "ナルト 01-05"},
	} {
		list := ReadNumber(c.file, c.folder)
		f := ParseFileIn(c.file, c.folder)
		if list.Value != c.want || NormalizeNumber(f.Number) != NormalizeNumber(c.want) {
			t.Errorf("%q in %q: list %q, matcher %q, want %q", c.file, c.folder, list.Value, f.Number, c.want)
		}
		if f.Series != c.series {
			t.Errorf("%q in %q: series %q, want %q", c.file, c.folder, f.Series, c.series)
		}
	}
}

// A - with a space before it can part the title from the number, so what a
// comic's own details say goes first.
func TestMinusOneIsSure(t *testing.T) {
	for file, want := range map[string]bool{"X-Men #-1.cbz": true, "X-Men -1.cbz": false, "X-Men -001 (1997).cbz": true, "X-Men ½.cbz": true, "X-Men 1A.cbz": true} {
		if _, sure := IssueNumber(file, "X-Men"); sure != want {
			t.Errorf("%q: sure %v, want %v", file, sure, want)
		}
	}
}

func TestSameNumber(t *testing.T) {
	for _, same := range [][]string{
		{"½", "1/2", "0.5", ".5", "00.5"}, {"1½", "1.5", "01.5"}, {"18.HU", "018.hu", "18HU"}, {"1A", "001a"}, {"-1", "-01"},
		{"0", "00"}, {"1000000"}, {"4AU", "004AU"},
	} {
		for _, s := range same[1:] {
			if a, b := NormalizeNumber(same[0]), NormalizeNumber(s); a != b {
				t.Errorf("%q is %q, %q is %q", same[0], a, s, b)
			}
		}
	}
	for in, want := range map[string]string{"004": "4", "012.5": "12.5", "0": "0", "00": "0", "-01": "-1", "½": "½", "01½": "1½", "000A": "0A",
		"018.HU": "18.HU", ".5": "0.5", "0.5": "0.5"} {
		if got := TrimNumber(in); got != want {
			t.Errorf("TrimNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestByNumber(t *testing.T) {
	up := map[string]int{NormalizeNumber("1"): 1, NormalizeNumber("2A"): 2, NormalizeNumber("2"): 3, NormalizeNumber("18.HU"): 4, NormalizeNumber("18"): 5, NormalizeNumber("0.5"): 6}
	for number, want := range map[string]int{"1": 1, "1A": 1, "2a": 2, "2B": 3, "18HU": 4, "18AU": 0, "½": 6, "-1": 0} {
		if got, _ := ByNumber(up, number); got != want {
			t.Errorf("ByNumber(%q) = %d, want %d", number, got, want)
		}
	}
}
