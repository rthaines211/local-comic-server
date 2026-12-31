package config

import (
	"fmt"
	"strings"
	"time"
)

// QuietHours is a part of each day, in minutes from midnight by this computer's
// clock. It can go past midnight. The zero value is no time at all.
type QuietHours struct{ from, to int }

// ReadQuietHours reads "23:00-07:30"; "" and "off" are none.
func ReadQuietHours(text string) (q QuietHours, err error) {
	text = strings.TrimSpace(text)
	if text == "" || text == "off" {
		return q, nil
	}
	from, to, ok := strings.Cut(text, "-")
	for _, part := range []struct {
		text string
		into *int
	}{{from, &q.from}, {to, &q.to}} {
		at, perr := time.Parse("15:04", strings.TrimSpace(part.text))
		if perr != nil {
			ok = false
			break
		}
		*part.into = at.Hour()*60 + at.Minute()
	}
	if !ok || q.from == q.to {
		return QuietHours{}, fmt.Errorf("quiet hours are written like 01:00-07:00, not %q", text)
	}
	return q, nil
}

// ParseQuietHours is ReadQuietHours that takes what it can't read for none; the
// server says so when it starts.
func ParseQuietHours(text string) QuietHours {
	q, _ := ReadQuietHours(text)
	return q
}

func (q QuietHours) String() string {
	if q == (QuietHours{}) {
		return ""
	}
	return fmt.Sprintf("%02d:%02d-%02d:%02d", q.from/60, q.from%60, q.to/60, q.to%60)
}

// In reports whether at is in the quiet hours.
func (q QuietHours) In(at time.Time) bool {
	m := at.Hour()*60 + at.Minute()
	if q.from <= q.to {
		return m >= q.from && m < q.to
	}
	return m >= q.from || m < q.to
}

// LastEnd is when they last ended, before or at at; zero when there are none.
func (q QuietHours) LastEnd(at time.Time) time.Time {
	if q == (QuietHours{}) {
		return time.Time{}
	}
	end := time.Date(at.Year(), at.Month(), at.Day(), q.to/60, q.to%60, 0, 0, at.Location())
	if end.After(at) {
		end = time.Date(at.Year(), at.Month(), at.Day()-1, q.to/60, q.to%60, 0, 0, at.Location())
	}
	return end
}

// NextEnd is when they end next, after at; zero when there are none.
func (q QuietHours) NextEnd(at time.Time) time.Time {
	last := q.LastEnd(at)
	if last.IsZero() {
		return last
	}
	return last.AddDate(0, 0, 1)
}
