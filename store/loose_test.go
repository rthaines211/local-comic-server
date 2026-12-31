package store

import "testing"

func TestLooseSeriesName(t *testing.T) {
	for file, want := range map[string]string{
		"Batman 001.cbz":                         "Batman",
		"Batman 001 (2016) (Digital) (Zone).cbz": "Batman",
		"Batman #12.cbr":                         "Batman",
		"Batman 125 - Failsafe.cbz":              "Batman",
		"Batman 024 Every Epilogue Part 2.cbz":   "Batman",
		"Batman - 001.cbz":                       "Batman",
		"Batman Annual 001 (2017).cbz":           "Batman Annual",
		"100 Bullets 001.cbz":                    "100 Bullets",
		"100 Bullets 12.cbz":                     "100 Bullets",
		"Spider-Man 2099 001.cbz":                "Spider-Man 2099",
		"Blade Runner 2049 - 003.cbz":            "Blade Runner 2049",
		"What If... 001.cbz":                     "What If...",
		"Saga Vol 1.cbz":                         "Saga",
		"Saga v02 (2013).cbz":                    "Saga",
		"Saga TPB 03.cbz":                        "Saga",
		"Naruto v01 c003.cbz":                    "Naruto",
		"Naruto Ch. 12.cbz":                      "Naruto",
		"Wolverine 1 of 4.cbz":                   "Wolverine",
		"Wolverine 01 (of 04).cbz":               "Wolverine",
		"wolverine_002.cbz":                      "wolverine",
		"Saga.001.2012.Digital.cbz":              "Saga",
		"Vitamin C 12.cbz":                       "Vitamin C",
		"Watchmen.pdf":                           "Watchmen",
		"Batman Year One (1987).pdf":             "Batman Year One",
		"001.cbz":                                "Comics",
		"#3 Home.cbz":                            "Comics",
		"01 - The Beginning.cbz":                 "Comics",
		"(2016).cbz":                             "Comics",
		"ナルト 001.cbz":                            "ナルト",
	} {
		if got := LooseSeriesName(file, "Comics"); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
}

func TestRootOfIDs(t *testing.T) {
	iss := func(rels ...string) (out []Issue) {
		for _, r := range rels {
			name := r
			for i := range r {
				if r[i] == '/' {
					name = r[i+1:]
				}
			}
			out = append(out, Issue{ID: PathToID(r), Filename: name})
		}
		return out
	}
	for _, c := range []struct {
		folder string
		issues []Issue
		want   string
	}{
		{"/c/DC/Batman", iss("DC/Batman/1.cbz"), "/c"},
		{"/c/DC/Batman", iss("Batman/1.cbz"), "/c/DC"},
		{"/c/DC/DC", iss("DC/1.cbz"), "/c/DC"},
		{"/c/DC/DC", iss("DC/DC/1.cbz"), "/c"},
		{"/c/Naruto", iss("Naruto/Volume 1/1.cbz"), "/c"},
		{"/c/Saga", iss("1.cbz", "Saga/2.cbz"), "/c"},       // with a loose one
		{"/c/Rook", iss("Rook!/1.cbz", "Rook/2.cbz"), "/c"}, // with a twin's
		{"/c/dc/batman", iss("DC/Batman/1.cbz"), "/c"},
		{"/c/.loose/Saga", iss("Saga 1.cbz"), "/c"},
		{"/c/Saga", nil, ""},
		{"/c/Saga", []Issue{{ID: "c1", Filename: "1.cbz"}}, ""},
	} {
		if got, _ := rootOfIDs(c.folder, c.issues); got != c.want {
			t.Errorf("%s: %q, want %q", c.folder, got, c.want)
		}
	}
}
