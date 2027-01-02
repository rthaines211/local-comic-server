package localcv

import (
	"errors"
	"testing"
)

func TestEmptyFindsNothing(t *testing.T) {
	d, err := Empty()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if !d.IsEmpty() {
		t.Error("it doesn't say so")
	}
	if _, err := d.IssueByID(1); !errors.Is(err, ErrNotFound) {
		t.Errorf("issue: %v", err)
	}
	if _, err := d.VolumeByID(1); !errors.Is(err, ErrNotFound) {
		t.Errorf("volume: %v", err)
	}
	if _, err := d.IssueByFirstPageMD5("aa"); !errors.Is(err, ErrNotFound) {
		t.Errorf("first page: %v", err)
	}
	for what, ask := range map[string]func() (int, error){
		"issues":  func() (int, error) { x, err := d.IssuesByVolume(1); return len(x), err },
		"covers":  func() (int, error) { x, err := d.CoversByVolume(1); return len(x), err },
		"credits": func() (int, error) { x, err := d.CreditsByVolume(1); return len(x), err },
		"volumes": func() (int, error) { x, err := d.AllVolumes(); return len(x), err },
		"arcs":    func() (int, error) { x, err := d.ArcCredits([]int64{1}); return len(x), err },
	} {
		if n, err := ask(); n != 0 || err != nil {
			t.Errorf("%s: %d %v", what, n, err)
		}
	}
}
