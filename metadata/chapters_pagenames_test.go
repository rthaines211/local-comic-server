package metadata

import (
	"fmt"
	"slices"
	"testing"
)

// run is pages named by format, from number from to number to.
func run(format string, from, to int) (out []string) {
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf(format, i))
	}
	return out
}

func TestPageNameChapters(t *testing.T) {
	join := slices.Concat[[]string]
	for name, c := range map[string]struct {
		pages []string
		want  []Chapter
	}{
		"issues": {join(run("Saga 001-%03d.jpg", 0, 21), run("Saga 002-%03d.jpg", 0, 21)),
			[]Chapter{{0, "Saga 001"}, {22, "Saga 002"}}},
		"issues with tags, in a folder": {join(run("TPB/Saga 001 (2012) (digital) (Son-Empire) %03d.jpg", 1, 5), run("TPB/Saga 002 (2012) (digital) (Son-Empire) %03d.jpg", 1, 5)),
			[]Chapter{{0, "Saga 001"}, {5, "Saga 002"}}},
		"page words":   {join(run("Saga_01_p%02d.png", 1, 4), run("Saga_02_p%02d.png", 1, 4)), []Chapter{{0, "Saga 01"}, {4, "Saga 02"}}},
		"only numbers": {join(run("01-%03d.jpg", 1, 6), run("02-%03d.jpg", 1, 6)), []Chapter{{0, "Chapter 1"}, {6, "Chapter 2"}}},
		"chapters counted through": {join(run("One Piece v01 c001 (v01) - p%03d [Digital].jpg", 0, 50), run("One Piece v01 c002 (v01) - p%03d [Digital].jpg", 51, 80), run("One Piece v01 c002.5 (v01) - p%03d [Digital].jpg", 81, 90)),
			[]Chapter{{0, "Chapter 1"}, {51, "Chapter 2"}, {81, "Chapter 2.5"}}},
		"spreads and a scanner's page": {join(run("Saga 001-%03d.jpg", 1, 9), []string{"Saga 001-010-011.jpg"}, run("Saga 001-%03d.jpg", 12, 20), []string{"zEmpire.jpg"}, run("Saga 002-%03d.jpg", 1, 9)),
			[]Chapter{{0, "Saga 001"}, {20, "Saga 002"}}},

		"one issue":               {run("Saga 001-%03d.jpg", 0, 30), nil},
		"plain numbers":           {run("%03d.jpg", 0, 30), nil},
		"one issue with a spread": {join(run("Saga 001-%03d.jpg", 1, 9), []string{"Saga 001-010-011.jpg"}, run("Saga 001-%03d.jpg", 12, 20)), nil},
		"all spreads":             {[]string{"01-02.jpg", "03-04.jpg", "05-06.jpg", "07-08.jpg", "09-10.jpg"}, nil},
		"a second camera":         {join(run("IMG_20230101_%06d.jpg", 120000, 120009), run("IMG_20230102_%06d.jpg", 90000, 90009)), nil},
		"no numbers":              {join(run("cover%d.jpg", 1, 5), run("extra%d.jpg", 1, 5)), nil},
		"mixed up":                {join(run("A1-%d.jpg", 1, 4), run("A2-%d.jpg", 1, 4), run("A1-%d.jpg", 1, 4)), nil},
		"no pages":                {nil, nil},
	} {
		if got := PageNameChapters(c.pages); !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
