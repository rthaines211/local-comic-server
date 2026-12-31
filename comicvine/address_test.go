package comicvine

import "testing"

func TestParseAddress(t *testing.T) {
	for _, c := range []struct {
		in            string
		volume, issue int
	}{
		{"https://comicvine.gamespot.com/saga/4050-46568/", 46568, 0},
		{" http://www.comicvine.com/saga/4050-46568 ", 46568, 0},
		{"comicvine.gamespot.com/saga/4050-46568/?tab=issues#x", 46568, 0},
		{"https://comicvine.gamespot.com/100-bullets-4000-1/4050-7257/", 7257, 0},
		{"4050-46568", 46568, 0},
		{"https://comicvine.gamespot.com/saga-1/4000-317966/", 0, 317966},
		{"https://comicvine.gamespot.com/brian-k-vaughan/4040-1537/", 0, 0},
		{"https://example.com/saga/4050-46568/", 0, 0},
		{"https://comicvine.gamespot.com.example.com/saga/4050-46568/", 0, 0},
		{"Saga 2012", 0, 0},
		{"4050", 0, 0},
		{"https://comicvine.gamespot.com/saga/4050-99999999999/", 0, 0},
		{"", 0, 0},
	} {
		volume, issue, ok := ParseAddress(c.in)
		if volume != c.volume || issue != c.issue || ok != (c.volume+c.issue > 0) {
			t.Errorf("%q: %d, %d, %v", c.in, volume, issue, ok)
		}
	}
	if v, _, _ := ParseAddress(VolumeURL(46568)); v != 46568 {
		t.Error(v)
	}
}
