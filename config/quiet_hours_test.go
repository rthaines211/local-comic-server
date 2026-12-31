package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadQuietHours(t *testing.T) {
	for text, want := range map[string]string{
		"": "", "off": "", " 01:00 - 07:00 ": "01:00-07:00", "23:30-6:05": "23:30-06:05", "00:00-23:59": "00:00-23:59",
	} {
		if q, err := ReadQuietHours(text); err != nil || q.String() != want {
			t.Errorf("%q: %q %v, want %q", text, q, err, want)
		}
	}
	for _, text := range []string{"1-7", "01:00", "01:00-", "-", "25:00-07:00", "01:00-01:00", "nights", "01:00-07:00-09:00"} {
		if q, err := ReadQuietHours(text); err == nil || q != (QuietHours{}) {
			t.Errorf("%q: %q %v", text, q, err)
		}
	}
}

func TestQuietHours(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 5, day, hour, minute, 30, 0, time.Local) }
	for _, c := range []struct {
		hours string
		now   time.Time
		in    bool
		ended time.Time
	}{
		{"01:00-07:00", at(2, 0, 59), false, at(1, 7, 0)},
		{"01:00-07:00", at(2, 1, 0), true, at(1, 7, 0)},
		{"01:00-07:00", at(2, 6, 59), true, at(1, 7, 0)},
		{"01:00-07:00", at(2, 7, 0), false, at(2, 7, 0)},
		{"23:00-07:00", at(2, 22, 59), false, at(2, 7, 0)},
		{"23:00-07:00", at(2, 23, 0), true, at(2, 7, 0)},
		{"23:00-07:00", at(3, 3, 0), true, at(2, 7, 0)},
		{"23:00-07:00", at(3, 7, 0), false, at(3, 7, 0)},
	} {
		q := ParseQuietHours(c.hours)
		if got := q.In(c.now); got != c.in {
			t.Errorf("%s at %v: %v", c.hours, c.now, got)
		}
		if got := q.LastEnd(c.now); !got.Equal(c.ended.Add(-30 * time.Second)) {
			t.Errorf("%s at %v ended %v, want %v", c.hours, c.now, got, c.ended)
		}
	}
	if none := (QuietHours{}); none.In(at(2, 0, 0)) || !none.LastEnd(at(2, 0, 0)).IsZero() {
		t.Error("no quiet hours, and yet some")
	}
}

func TestQuietHoursAreKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetScanQuietHours("01:00-07:00"); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(path); err != nil || c.Snapshot().QuietHours.String() != "01:00-07:00" {
		t.Errorf("%v %v", c.Snapshot().QuietHours, err)
	}
	t.Setenv("GUTTER_SCAN_QUIET_HOURS", "22:00-08:00")
	if c, err = Load(path); err != nil || c.Snapshot().QuietHours.String() != "22:00-08:00" {
		t.Errorf("%v %v", c.Snapshot().QuietHours, err)
	}
	c.SetScanInterval("1h0m0s") // saves the file, without what the environment says
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "01:00-07:00") || strings.Contains(string(b), "22:00") {
		t.Errorf("%s", b)
	}
}
