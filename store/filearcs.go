package store

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// FileArc is a story arc a comic names in its own details, with its place in it
// ("" when it doesn't say).
type FileArc struct {
	Name   string `json:"name"`
	Number string `json:"number,omitempty"`
}

// fileArcMin is how many comics in the library make an arc.
const fileArcMin = 2

func arcsJSON(arcs []FileArc) string {
	if len(arcs) == 0 {
		return "[]"
	}
	b, err := json.Marshal(arcs)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// arcKey is an arc's name as compared.
func arcKey(name string) string { return FoldName(strings.Join(strings.Fields(name), " ")) }

type fileArcIssue struct {
	arcCopy
	name string // of the arc, as this comic has it
	at   float64
	ok   bool // at is known
}

// RebuildFileArcs makes the source='file' arcs again from what the comics say:
// the comics that name the same arc, by the numbers they give and then by date.
// An arc of the same name that a person made, or that came from Mylar or
// ComicVine, takes its place. updated_at moves only on change, so that devices
// get only what is new. It returns how many arcs changed.
func (s *Store) RebuildFileArcs() (changed int, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT i.id, s.name, i.number, COALESCE(NULLIF(e.cover_date, ''), f.date, ''), COALESCE(` + shownPublisher + `, ''), f.arcs
		FROM issue_file_dates f JOIN issues i ON i.id = f.issue_id JOIN series s ON s.id = i.series_id
		LEFT JOIN series_enrichment se ON se.series_id = s.id
		LEFT JOIN issue_enrichment e ON e.issue_id = i.id
		WHERE f.arcs > '[]'`)
	if err != nil {
		return 0, err
	}
	byName := map[string][]fileArcIssue{}
	for rows.Next() {
		var c arcCopy
		var list string
		if err := rows.Scan(&c.issueID, &c.seriesName, &c.number, &c.coverDate, &c.publisher, &list); err != nil {
			rows.Close()
			return 0, err
		}
		var arcs []FileArc
		json.Unmarshal([]byte(list), &arcs)
		seen := map[string]bool{}
		for _, a := range arcs {
			key := arcKey(a.Name)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			f := fileArcIssue{arcCopy: c, name: strings.Join(strings.Fields(a.Name), " ")}
			f.at, f.ok = parseNum(strings.TrimSpace(a.Number))
			byName[key] = append(byName[key], f)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	taken := map[string]bool{}
	names, err := queryStrings(tx, `SELECT name FROM story_arcs WHERE source <> 'file'`)
	if err != nil {
		return 0, err
	}
	for _, n := range names {
		taken[arcKey(n)] = true
	}
	existing, err := loadArcs(tx, "file", true)
	if err != nil {
		return 0, err
	}
	keep := map[string]bool{}
	for key, all := range byName {
		if taken[key] {
			continue
		}
		for publisher, issues := range byPublisher(all) {
			if len(issues) < fileArcMin {
				continue
			}
			sort.Slice(issues, func(i, j int) bool {
				a, b := issues[i], issues[j]
				if a.ok != b.ok {
					return a.ok
				}
				if a.at != b.at {
					return a.at < b.at
				}
				return readingOrderLess(a.arcCopy, b.arcCopy)
			})
			want := arcState{}
			var pubs, dates, spelled []string
			for _, c := range issues {
				want.members = append(want.members, c.issueID)
				pubs, dates, spelled = append(pubs, c.publisher), append(dates, c.coverDate), append(spelled, c.name)
			}
			want.publisher, want.start, want.end = arcMeta(pubs, dates)
			want.name, _, _ = arcMeta(spelled, nil) // the spelling most of them have
			sum := sha256.Sum256([]byte(key + "\x00" + publisher))
			id := fmt.Sprintf("file-%x", sum[:8])
			keep[id] = true
			if cur, ok := existing[id]; ok && cur.name == want.name && cur.publisher == want.publisher &&
				cur.start == want.start && cur.end == want.end && slices.Equal(cur.members, want.members) {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO story_arcs (id, name, image_url, cv_arc_id, total_issues, source, publisher, start_year, end_year, updated_at)
				VALUES (?, ?, '', '', 0, 'file', ?, ?, ?, CURRENT_TIMESTAMP)
				ON CONFLICT(id) DO UPDATE SET name = excluded.name, publisher = excluded.publisher,
					start_year = excluded.start_year, end_year = excluded.end_year, updated_at = CURRENT_TIMESTAMP`,
				id, want.name, want.publisher, want.start, want.end); err != nil {
				return 0, err
			}
			if _, err := tx.Exec(`DELETE FROM story_arc_issues WHERE arc_id = ?`, id); err != nil {
				return 0, err
			}
			for pos, issueID := range want.members {
				if _, err := tx.Exec(`INSERT INTO story_arc_issues (arc_id, issue_id, position) VALUES (?, ?, ?)`, id, issueID, pos); err != nil {
					return 0, err
				}
			}
			changed++
		}
	}
	for id := range existing {
		if keep[id] {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM story_arcs WHERE id = ? AND source = 'file'`, id); err != nil {
			return 0, err
		}
		changed++
	}
	return changed, tx.Commit()
}

// byPublisher splits comics that name the same arc: many stories are called
// "Origin", and those of two publishers aren't one. Comics whose publisher isn't
// known go with the most. "" is the key when there is no more than one.
func byPublisher(issues []fileArcIssue) map[string][]fileArcIssue {
	by := map[string][]fileArcIssue{}
	for _, i := range issues {
		by[FoldName(i.publisher)] = append(by[FoldName(i.publisher)], i)
	}
	unknown := by[""]
	delete(by, "")
	if len(by) < 2 {
		return map[string][]fileArcIssue{"": issues}
	}
	most := ""
	for p, list := range by {
		if most == "" || len(list) > len(by[most]) || len(list) == len(by[most]) && p < most {
			most = p
		}
	}
	by[most] = append(by[most], unknown...)
	return by
}
