package enrichment

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/rthaines211/gutter-server/store"
)

func TestMissing(t *testing.T) {
	volume := []string{"0", "1", "1.5", "2", "3", "4", "5", "6", "7", "8", "9", "10"}
	for _, c := range []struct {
		files []string // "name|number"
		want  []int
	}{
		{[]string{"Saga 001|1", "Saga 002|2", "Saga 003|3"}, nil},
		{[]string{"Saga 002|2", "Saga 004|4", "Saga 007|7"}, []int{3, 5, 6}},
		{[]string{"Saga 001|1", "Saga 002-004|2", "Saga 006|6"}, []int{5}},
		{[]string{"Saga 001a|1A", "Saga 003|3"}, []int{2}},
		{[]string{"Saga 001|1", "Saga 012|12", "Saga 014|14"}, []int{2, 3, 4, 5, 6, 7, 8, 9, 10}}, // no 13: the volume doesn't have it
		{[]string{"Saga 001|1", "Saga 002|2", "Saga Annual 005|5"}, nil},
		{[]string{"Saga|", "Saga 5|5"}, nil},
	} {
		s := &store.Series{Name: "Saga", FolderPath: "/c/Saga"}
		var issues []store.Issue
		for i, f := range c.files {
			for j := range f {
				if f[j] == '|' {
					issues = append(issues, store.Issue{ID: fmt.Sprint(i), Filename: f[:j] + ".cbz", Number: f[j+1:]})
				}
			}
		}
		if got := Missing(s, issues, volume); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %v, want %v", c.files, got, c.want)
		}
	}
}
