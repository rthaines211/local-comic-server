package admin

import (
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"
)

type LogLine struct {
	Time    string
	Level   string
	Message string
	Color   template.CSS
}

type LogCard struct {
	Name  string
	Lines []LogLine // newest first
	None  string    // when nothing was logged at all
}

type LogsData struct {
	Cards       []LogCard
	ActiveLevel string
	Total       int
}

const (
	levelInfo  = "INFO"
	levelWarn  = "WARN"
	levelError = "ERROR"
)

var levelColors = map[string]template.CSS{
	levelInfo:  "var(--text-secondary)",
	levelWarn:  "var(--amber-text)",
	levelError: "var(--red)",
}

var (
	logTrouble = regexp.MustCompile(`(?i)\b(fail(ed|ure|s)?|errors?|panic|fatal|can't|cannot|couldn't|could not|unreadable|damaged)\b`)
	noTrouble  = regexp.MustCompile(`(?i)\b(0|no) (errors?|fail(ed|ures?))\b`)
)

// messageLevel guesses how bad a message is from its words, because the server's
// log has no levels. It only colors and filters: every message is shown.
func messageLevel(msg string) string {
	if strings.Contains(msg, "WARNING") {
		return levelWarn
	}
	if logTrouble.MatchString(noTrouble.ReplaceAllString(msg, "")) {
		return levelError
	}
	return levelInfo
}

func (a *Admin) handleLogs(w http.ResponseWriter, r *http.Request) {
	data := a.baseData("logs")
	data.Title = "Logs"
	d := LogsData{ActiveLevel: r.URL.Query().Get("level")}
	server := LogCard{Name: "What the server says", None: "The server hasn't said anything yet."}
	requests := LogCard{Name: "What it was asked", None: "No requests yet."}
	line := func(at, level, msg string) (LogLine, bool) {
		d.Total++
		return LogLine{Time: at, Level: level, Message: msg, Color: levelColors[level]},
			d.ActiveLevel == "" || level == d.ActiveLevel
	}

	if a.ServerLog != nil {
		said := a.ServerLog.Recent(1000)
		for i := len(said) - 1; i >= 0; i-- {
			if strings.TrimSpace(said[i].Message) == "" {
				continue
			}
			// The logger's own date and time are in the column before it.
			msg := logStamp.ReplaceAllString(said[i].Message, "")
			if l, shown := line(said[i].Time.Format("Jan 2 15:04:05"), messageLevel(msg), msg); shown {
				server.Lines = append(server.Lines, l)
			}
		}
	}
	if a.RequestLog != nil {
		for _, e := range a.RequestLog.Recent(100) {
			level := levelInfo
			if e.StatusCode >= 500 {
				level = levelError
			} else if e.StatusCode >= 400 {
				level = levelWarn
			}
			msg := fmt.Sprintf("%s %s %d %dms", e.Method, e.Path, e.StatusCode, e.Duration.Milliseconds())
			if l, shown := line(e.Timestamp.Format("15:04:05"), level, msg); shown {
				requests.Lines = append(requests.Lines, l)
			}
		}
	}
	d.Cards = []LogCard{server, requests}
	data.Content = d
	a.render(w, "logs.html", data)
}

var logStamp = regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d(\.\d+)? `)
