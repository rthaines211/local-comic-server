package server

import (
	"fmt"
	"testing"
)

func number(n string) string { return "<Number>" + n + "</Number>" }

// Tasks 115 to 117: the numbers as they are listed, in the order to read them.
func TestUnusualNumbersInTheLibrary(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	for _, f := range []string{"Wolverine/Wolverine 001.cbz", "Wolverine/Wolverine -1.cbz", "Wolverine/Wolverine ½.cbz", "Wolverine/Wolverine 1½.cbz",
		"Wolverine/Wolverine 1000000.cbz", "Wolverine/Wolverine 002B.cbz", "Wolverine/Wolverine 002A.cbz", "Wolverine/Wolverine 002.cbz",
		"Wolverine/Wolverine 010.cbz", "Wolverine/Wolverine 002.HU.cbz", "Wolverine/Wolverine 003AU.cbz", "Naruto/第10巻.cbz", "Naruto/第01巻.cbz", "Naruto/第02巻.cbz"} {
		info(t, root, f, "")
	}
	mustScan(t, srv, root)
	wantSays(t, srv, "wolverine", " |  |  | 0 |  | -1,½,1,1½,2,2A,2B,2.HU,3AU,10,1000000")
	wantSays(t, srv, "naruto", " |  |  | 0 |  | 1,2,10")
}

// Task 128: the number in a comic's details goes before the one in its name, and
// a typed one before both.
func TestTheNumberInTheDetailsWins(t *testing.T) {
	root, srv := t.TempDir(), newTestServer(t)
	info(t, root, "Saga/Saga 001.cbz", number("5"))
	info(t, root, "Saga/Saga 002.cbz", number("0007"))
	info(t, root, "Saga/Saga 003.cbz", "")
	info(t, root, "Saga/Saga 006.cbz", number("9"))
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", " |  |  | 0 |  | 3,5,7,9")

	id := pathToID("Saga/Saga 006.cbz")
	if code := call(t, srv, "PATCH", "/comics/"+id+"/metadata", `{"number":"12"}`, nil); code != 204 {
		t.Fatalf("typing a number: %d", code)
	}
	info(t, root, "Saga/Saga 006.cbz", number("10"))
	info(t, root, "Saga/Saga 001.cbz", number("4"))
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", " |  |  | 0 |  | 3,4,7,12")
}

// Details that can't be right leave the number of the name.
func TestTheNumberInTheNameStays(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"copied from the first to all": {"001": "1", "002": "1", "003": "1"},
		"a second 1":                   {"001": "", "002": "1", "003": "3"},
		"not known":                    {"001": "", "002": "0", "003": "-1"},
		"words":                        {"001": "One", "002": "2016", "003": "TPB"},
	} {
		root, srv := t.TempDir(), newTestServer(t)
		for n, tag := range files {
			info(t, root, "Saga/Saga "+n+".cbz", number(tag))
		}
		mustScan(t, srv, root)
		if got := says(t, srv, "saga"); got != " |  |  | 0 |  | 1,2,3" {
			t.Errorf("%s: %s", name, got)
		}
	}
	root, srv := t.TempDir(), newTestServer(t)
	for _, n := range []string{"1A", "1B", "18.HU", "½"} { // taggers leave the letters out
		info(t, root, fmt.Sprintf("Saga/Saga %s.cbz", n), number(map[string]string{"18.HU": "18", "½": "0.5"}[n]))
	}
	mustScan(t, srv, root)
	wantSays(t, srv, "saga", " |  |  | 0 |  | ½,1A,1B,18.HU")
}
