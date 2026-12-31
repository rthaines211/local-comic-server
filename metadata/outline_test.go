package metadata

import (
	"reflect"
	"strings"
	"testing"
)

func TestOutlineChapters(t *testing.T) {
	many := []OutlineItem{{"Volume 1", 0, 0}, {"Volume 2", 10, 0}}
	for i := range 20 {
		many = append(many, OutlineItem{"Page", i, 1})
	}
	for name, c := range map[string]struct {
		items []OutlineItem
		pages int
		want  []Chapter
	}{
		"plain":                             {[]OutlineItem{{"One", 0, 0}, {"Two", 5, 0}}, 10, []Chapter{{0, "One"}, {5, "Two"}}},
		"out of order":                      {[]OutlineItem{{"Two", 5, 0}, {"One", 0, 0}}, 10, []Chapter{{0, "One"}, {5, "Two"}}},
		"one only":                          {[]OutlineItem{{"Saga", 0, 0}}, 10, nil},
		"every page":                        {many[2:], 20, nil},
		"a line per page under the volumes": {many, 20, []Chapter{{0, "Volume 1"}, {10, "Volume 2"}}},
		"volumes with chapters": {[]OutlineItem{{"Volume 1", 0, 0}, {"Chapter 1", 0, 1}, {"Chapter 2", 4, 1}, {"Volume 2", 8, 0}, {"Chapter 1", 8, 1}, {"Extra", 12, 1}}, 20,
			[]Chapter{{0, "Volume 1 - Chapter 1"}, {4, "Chapter 2"}, {8, "Volume 2 - Chapter 1"}, {12, "Extra"}}},
		"headings that lead nowhere": {[]OutlineItem{{"Part 1", -1, 0}, {"A", 1, 1}, {"Part 2", -1, 0}, {"B", 6, 1}, {"gone", 99, 1}}, 20, []Chapter{{1, "A"}, {6, "B"}}},
		"same page twice":            {[]OutlineItem{{"A", 1, 0}, {"A again", 1, 0}, {"B", 6, 0}}, 20, []Chapter{{1, "A"}, {6, "B"}}},
		"untidy titles":              {[]OutlineItem{{" \x00 ", 1, 0}, {"Saga\n  002.pdf", 6, 0}, {strings.Repeat("é", 90), 8, 0}}, 20, []Chapter{{1, "Chapter 1"}, {6, "Saga 002"}, {8, strings.Repeat("é", 80)}}},
		"deep under nothing":         {[]OutlineItem{{"A", 1, 3}, {"B", 6, 2}}, 20, []Chapter{{1, "A"}, {6, "B"}}},
		"none":                       {nil, 20, nil},
	} {
		if got := OutlineChapters(c.items, c.pages); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
