package server

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// trial/start.sh reads comics.tsv with the shell, which joins two tabs into one and
// makes files and folders of what it finds. So each line must be whole, and plain.
func TestTheTrialsListOfComicsIsWhole(t *testing.T) {
	list, err := os.ReadFile("../trial/comics.tsv")
	if err != nil {
		t.Fatal(err)
	}
	name := regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 ,'-]*$`)
	address := regexp.MustCompile(`^https://upload\.wikimedia\.org/wikipedia/commons/[A-Za-z0-9/_.,%()!'-]+\.(jpg|jpeg|png|gif)$`)
	fingerprint := regexp.MustCompile(`^[0-9a-f]{40}$`)
	series := map[string]bool{}
	ended := map[string]bool{}
	var last string
	var lastPage int
	for i, line := range strings.Split(strings.TrimRight(string(list), "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 11 {
			t.Errorf("line %d has %d parts, not 11", i+1, len(f))
			continue
		}
		for n, part := range f {
			if strings.TrimSpace(part) == "" || strings.ContainsAny(part, "\r\\") {
				t.Errorf("line %d: part %d is empty or has a sign the shell reads in its own way: %q", i+1, n+1, part)
			}
		}
		if !name.MatchString(f[0]) {
			t.Errorf("line %d: %q can't be a folder's name", i+1, f[0])
		}
		series[f[0]] = true
		printed, err := time.Parse("2006-01-02", f[3])
		if err != nil {
			printed, err = time.Parse("2006", f[3])
		}
		if err != nil || printed.Year() > 1930 {
			t.Errorf("line %d: %q isn't a day or a year before 1931", i+1, f[3])
		}
		if !fingerprint.MatchString(f[9]) || !address.MatchString(f[10]) {
			t.Errorf("line %d: not a fingerprint and an address at Wikimedia: %q %q", i+1, f[9], f[10])
		}
		issue := f[0] + " " + f[2]
		page, err := strconv.Atoi(f[8])
		if issue != last {
			if ended[issue] {
				t.Errorf("line %d: the pages of %s aren't together", i+1, issue)
			}
			ended[last], last, lastPage = true, issue, 0
		}
		if err != nil || page != lastPage+1 {
			t.Errorf("line %d: page %q comes after page %d", i+1, f[8], lastPage)
		}
		lastPage = page
	}
	if len(series) != 10 {
		t.Errorf("%d series, and README.md says ten", len(series))
	}
}
