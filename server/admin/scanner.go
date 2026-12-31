package admin

import (
	"errors"
	"net/http"
	"strings"

	"github.com/rthaines211/gutter-server/config"
)

type ScannerData struct {
	Scan         ScanSnapshot
	Interval     string
	IntervalOpts []IntervalOption
	QuietFrom    string // "01:00", "" for no quiet hours
	QuietTo      string
	QuietProblem string
}

type IntervalOption struct {
	Value  string
	Label  string
	Active bool
}

func (a *Admin) handleScanner(w http.ResponseWriter, r *http.Request) {
	data := a.baseData("scanner")
	data.Title = "Scanner"

	interval := ""
	if a.Scheduler != nil {
		interval = a.Scheduler.Interval()
	}

	opts := []IntervalOption{
		{"off", "Manual", interval == ""},
		{"30m0s", "30 min", interval == "30m0s"},
		{"1h0m0s", "1 hour", interval == "1h0m0s"},
		{"6h0m0s", "6 hours", interval == "6h0m0s"},
		{"24h0m0s", "24 hours", interval == "24h0m0s"},
	}

	from, to := "", ""
	if a.Config != nil {
		from, to, _ = strings.Cut(a.Config.Snapshot().QuietHours.String(), "-")
	}
	problem := ""
	if r.URL.Query().Has("quiet_problem") {
		problem = "Not saved: fill in two different times, or leave both empty for no quiet hours."
	}

	data.Content = ScannerData{
		QuietFrom: from, QuietTo: to, QuietProblem: problem,
		Scan:         a.ScanState.Snapshot(),
		Interval:     interval,
		IntervalOpts: opts,
	}
	a.render(w, "scanner.html", data)
}

func (a *Admin) handleSetSchedule(w http.ResponseWriter, r *http.Request) {
	a.applySchedule(r.FormValue("interval"))
	http.Redirect(w, r, "/_admin/scanner", http.StatusSeeOther)
}

func (a *Admin) handleSetQuietHours(w http.ResponseWriter, r *http.Request) {
	from, to := r.FormValue("from"), r.FormValue("to")
	hours := from + "-" + to
	if from == "" && to == "" {
		hours = ""
	}
	if err := a.setQuietHours(hours); err != nil {
		http.Redirect(w, r, "/_admin/scanner?quiet_problem", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/_admin/scanner", http.StatusSeeOther)
}

// setQuietHours saves when no scan starts by itself; "" and "off" for never. The
// scheduler and all else that waits for them ask each time.
func (a *Admin) setQuietHours(hours string) error {
	q, err := config.ReadQuietHours(hours)
	if err != nil {
		return err
	}
	return a.Config.SetScanQuietHours(q.String())
}

func (a *Admin) applySchedule(interval string) {
	if a.Scheduler != nil {
		a.Scheduler.UpdateInterval(interval)
	}
	if a.Config != nil {
		a.Config.SetScanInterval(interval)
	}
}

// ErrBadInterval is a schedule outside the console's choices.
var ErrBadInterval = errors.New("interval must be off, 30m0s, 1h0m0s, 6h0m0s or 24h0m0s")

// setSchedule is the JSON API's validated entry; "off" is stored as "".
func (a *Admin) setSchedule(interval string) error {
	switch interval {
	case "", "30m0s", "1h0m0s", "6h0m0s", "24h0m0s":
	case "off":
		interval = ""
	default:
		return ErrBadInterval
	}
	a.applySchedule(interval)
	return nil
}
