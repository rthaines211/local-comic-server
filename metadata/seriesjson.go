package metadata

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// SeriesInfo is what a series.json says about the series in its folder.
type SeriesInfo struct {
	Name, Publisher, Description string
	Year                         int // when the series began
}

// ParseSeriesJSON reads the series.json that Mylar leaves in a series' folder:
// {"version": "1.0.2", "metadata": {"name": …}}. In its first version metadata
// was a list of one, with every value a string.
// https://github.com/mylar3/mylar3/wiki/series.json-schema-(version-1.0.2)
func ParseSeriesJSON(data []byte) (*SeriesInfo, error) {
	var file struct {
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &file); err != nil {
		return nil, err
	}
	raw := bytes.TrimSpace(file.Metadata)
	if len(raw) > 0 && raw[0] == '[' {
		var list []json.RawMessage
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return nil, errors.New("series.json: nothing in it")
		}
		raw = list[0]
	}
	if len(raw) == 0 || raw[0] != '{' {
		return nil, errors.New("series.json: no metadata in it")
	}
	// Each value may be text, a number or null, so one odd value loses only itself.
	var m struct {
		Name, Publisher, Year any
		Text                  any `json:"description_text"`
		Formatted             any `json:"description_formatted"`
		Description           any `json:"description"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	text := func(v any) string { s, _ := v.(string); return strings.TrimSpace(s) }
	info := &SeriesInfo{
		Name:      strings.Join(strings.Fields(text(m.Name)), " "),
		Publisher: CanonicalPublisher(text(m.Publisher)),
	}
	// The formatted one has its line breaks; the other lost them, with no space
	// in their place.
	for _, d := range []any{m.Formatted, m.Text, m.Description} {
		if info.Description = text(d); info.Description != "" {
			break
		}
	}
	switch y := m.Year.(type) {
	case float64:
		info.Year = int(y)
	case string:
		info.Year, _ = strconv.Atoi(strings.TrimSpace(y))
	}
	if info.Year < 1800 || info.Year > 2200 {
		info.Year = 0
	}
	return info, nil
}
