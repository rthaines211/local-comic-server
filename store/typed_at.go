package store

import (
	"database/sql"
	"slices"
	"time"
)

// When each detail was typed. An iPad that was offline sends what was typed there
// days ago, and that must not take the place of what someone typed here since.
// What is handed back or undone counts as typed at that moment.
const typedAtSchema = `
	CREATE TABLE IF NOT EXISTS typed_at (
		id    TEXT NOT NULL,    -- a comic's or a series': they are never the same
		field TEXT NOT NULL,    -- as in the request: title, publisher, year
		at    INTEGER NOT NULL, -- unix ms
		PRIMARY KEY (id, field)
	);`

// laterTyped are those of fields that were typed after at. at 0 is now.
func laterTyped(tx *sql.Tx, id string, at int64, fields []string) ([]string, error) {
	if at <= 0 {
		return nil, nil
	}
	later, err := idsTx(tx, `SELECT field FROM typed_at WHERE id = ? AND at > ? ORDER BY field`, id, at)
	if err != nil {
		return nil, err
	}
	return only(later, func(f string) bool { return slices.Contains(fields, f) }), nil
}

func noteTypedAt(tx *sql.Tx, id string, at int64, fields []string) error {
	now := time.Now().UnixMilli()
	if at <= 0 || at > now {
		at = now
	}
	for _, f := range fields {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO typed_at (id, field, at) VALUES (?, ?, ?)`, id, f, at); err != nil {
			return err
		}
	}
	return nil
}

func (p *SeriesMetadataPatch) fields() (out []string) {
	for f, has := range map[string]bool{"name": p.Name != nil, "publisher": p.Publisher != nil, "writer": p.Writer != nil,
		"penciller": p.Penciller != nil, "description": p.Description != nil, "year": p.Year != nil, "genres": p.Genres != nil} {
		if has {
			out = append(out, f)
		}
	}
	return out
}

func (p *SeriesMetadataPatch) drop(fields []string) {
	for _, f := range fields {
		switch f {
		case "name":
			p.Name = nil
		case "publisher":
			p.Publisher = nil
		case "writer":
			p.Writer = nil
		case "penciller":
			p.Penciller = nil
		case "description":
			p.Description = nil
		case "year":
			p.Year = nil
		case "genres":
			p.Genres = nil
		}
	}
}

func (p *IssueMetadataPatch) texts() map[string]**string {
	return map[string]**string{"title": &p.Title, "summary": &p.Summary, "number": &p.Number, "format": &p.Format,
		"writer": &p.Writer, "penciller": &p.Penciller, "cover_date": &p.CoverDate}
}

func (p *IssueMetadataPatch) fields() (out []string) {
	for f, v := range p.texts() {
		if *v != nil {
			out = append(out, f)
		}
	}
	for f := range p.People {
		out = append(out, f)
	}
	return out
}

func (p *IssueMetadataPatch) drop(fields []string) {
	texts := p.texts()
	for _, f := range fields {
		if v, ok := texts[f]; ok {
			*v = nil
		}
		delete(p.People, f)
	}
}
