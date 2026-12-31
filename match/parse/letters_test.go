package parse

import "testing"

func TestFold(t *testing.T) {
	for in, want := range map[string]string{
		"Astérix": "asterix", "Aste\u0301rix": "asterix", "ŁÓDŹ": "lodz", "Œdipus": "oedipus", "Weiß": "weiss", "Tōkyō": "tokyo",
		"Søren Ægir": "soren aegir", "Đặng": "dang", "İstanbul": "istanbul", "Batman #1": "batman #1", "Don’t": "don't",
		"がか": "がか", "か\u3099": "が", "Ωμέγα": "ωμεγα", "Тайный": "тайный", "한글": "한글",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

// Tasks 118 and 119.
func TestTitlesThatAreOne(t *testing.T) {
	for _, same := range [][]string{
		{"The Sandman", "Sandman, The", "Sandman", "sandman , the"},
		{"Łódź", "Lodz"}, {"Œdipus", "Oedipus"}, {"Astérix", "Asterix"}, {"Les Schtroumpfs", "Schtroumpfs, Les"},
		{"L'Incal", "Incal, L'"}, {"Weiß", "Weiss"}, {"Tōkyō Ghoul", "Tokyo Ghoul"},
	} {
		for _, s := range same[1:] {
			if a, b := CanonicalKey(same[0]), CanonicalKey(s); a != b {
				t.Errorf("%q is %q, %q is %q", same[0], a, s, b)
			}
		}
	}
	for _, other := range [][2]string{{"がか", "かか"}, {"Paris, Texas", "Texas Paris"}, {"Sandman, Thee", "Sandman"}} {
		if CanonicalKey(other[0]) == CanonicalKey(other[1]) {
			t.Errorf("%q and %q are one", other[0], other[1])
		}
	}
}

func TestNumberAfterATitleWrittenAnotherWay(t *testing.T) {
	for _, c := range [][3]string{
		{"Asterix 24 Chez Les Belges 2.cbz", "Astérix", "24"},
		{"The Sandman 24 Season of Mists 3.cbz", "Sandman, The (1989)", "24"},
		{"Sandman 24 Season of Mists 3.cbz", "Sandman, The (1989)", "24"},
		{"100 Girls 12.cbz", "100 Girls, The", "12"},
	} {
		if got, _ := IssueNumber(c[0], c[1]); got != c[2] {
			t.Errorf("%q in %q: %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
