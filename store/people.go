package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Who made an issue is known from its match and from its own details. A person can
// type them too: the writer and the artist are in the issue's row, the others in
// issue_enrichment.people, where no match writes.

// PeopleFields are those others, as the app and ComicInfo.xml call them.
var PeopleFields = []string{"inker", "colorist", "letterer", "cover_artist", "editor"}

func peopleFrom(raw string) map[string]string {
	var out map[string]string
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// typePeopleTx is the people of an issue with more in the place of theirs, as JSON.
// A job that was typed empty stays in it: then nobody is shown.
func typePeopleTx(tx *sql.Tx, issueID string, more map[string]string) (string, error) {
	var raw string
	if err := tx.QueryRow(`SELECT people FROM issue_enrichment WHERE issue_id = ?`, issueID).Scan(&raw); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	all := peopleFrom(raw)
	if all == nil {
		all = map[string]string{}
	}
	for f, names := range more {
		if slices.Contains(PeopleFields, f) {
			all[f] = strings.Join(Names(names), ", ")
		}
	}
	b, err := json.Marshal(all)
	return string(b), err
}

func untypePeopleTx(tx *sql.Tx, issueID string, fields map[string]bool) error {
	var raw string
	if err := tx.QueryRow(`SELECT people FROM issue_enrichment WHERE issue_id = ?`, issueID).Scan(&raw); err != nil || raw == "" {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	all := peopleFrom(raw)
	for f, back := range fields {
		if back {
			delete(all, f)
		}
	}
	left := ""
	if len(all) > 0 {
		b, err := json.Marshal(all)
		if err != nil {
			return err
		}
		left = string(b)
	}
	_, err := tx.Exec(`UPDATE issue_enrichment SET people = ? WHERE issue_id = ?`, left, issueID)
	return err
}

// TypedPeople is who someone typed for a comic, by PeopleFields and "writer" and
// "penciller". An empty name says that there is nobody.
func (s *Store) TypedPeople(comicID string) (map[string]string, error) {
	var writer, penciller, raw string
	err := s.db.QueryRow(`SELECT COALESCE(i.writer, ''), COALESCE(i.penciller, ''), COALESCE(e.people, '')
		FROM issues i LEFT JOIN issue_enrichment e ON e.issue_id = i.id WHERE i.id = ?`, comicID).Scan(&writer, &penciller, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := peopleFrom(raw)
	if out == nil {
		out = map[string]string{}
	}
	if writer != "" {
		out["writer"] = PlainNames(writer)
	}
	if penciller != "" {
		out["penciller"] = PlainNames(penciller)
	}
	return out, nil
}

// Names splits a list of names, each once.
func Names(list string) (out []string) {
	for _, n := range strings.Split(PlainNames(list), ",") {
		n = strings.Join(strings.Fields(n), " ")
		if n != "" && !slices.ContainsFunc(out, func(have string) bool { return strings.EqualFold(have, n) }) {
			out = append(out, n)
		}
	}
	return out
}

func namesJSON(names []string) string {
	b, err := json.Marshal(append([]string{}, names...))
	if err != nil {
		return "[]"
	}
	return string(b)
}

func namesFrom(raw string) (names []string) {
	if raw != "" && raw != "[]" {
		_ = json.Unmarshal([]byte(raw), &names)
	}
	return names
}
