package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// Queues and reading orders are changed on several devices, also offline, and a
// device sends the whole list. So that two changes both last, a list that comes
// in is compared with the one that device had before, and only what it changed is
// done to ours.
//
// SpinRack before 1.4 doesn't say what it had. LCS knows what it last sent to
// each device, and what that device sent.
const listsSchema = `
	CREATE TABLE IF NOT EXISTS list_seen (
		device_id TEXT NOT NULL,
		kind      TEXT NOT NULL,           -- listQueue, listOrder
		list_id   TEXT NOT NULL,
		has       TEXT NOT NULL,           -- JSON of a ListState
		before    TEXT,                    -- what it had before has was sent to it; NULL = it surely has has
		sent_at   INTEGER NOT NULL DEFAULT 0, -- server_time of the sync that sent has, unix ms
		PRIMARY KEY (device_id, kind, list_id)
	);
	-- Lists that were deleted: a device that didn't know must not bring them back.
	CREATE TABLE IF NOT EXISTS lists_deleted (
		kind    TEXT NOT NULL,
		list_id TEXT NOT NULL,
		at      INTEGER NOT NULL,
		PRIMARY KEY (kind, list_id)
	);`

const (
	listQueue = "queue"
	listOrder = "order"
)

// ErrListDeleted: the list a device sent was deleted on another one.
var ErrListDeleted = errors.New("this list was deleted")

// ListState is a queue or a reading order as one device has it.
type ListState struct {
	Name     string   `json:"name"`
	Icon     string   `json:"icon,omitempty"`
	Color    string   `json:"color,omitempty"`
	Position int      `json:"position,omitempty"`
	Items    []string `json:"items"`
}

func (a ListState) same(b ListState) bool {
	return a.Name == b.Name && a.Icon == b.Icon && a.Color == b.Color && a.Position == b.Position && slices.Equal(a.Items, b.Items)
}

func (a ListState) mapped(now func(string) string) ListState {
	a.Items = distinct(a.Items, now)
	return a
}

// distinct is ids under the names they have now, each once.
func distinct(ids []string, now func(string) string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id = now(id); !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func setOf(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

func only(ids []string, keep func(string) bool) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if keep(id) {
			out = append(out, id)
		}
	}
	return out
}

// mergeList does to ours what was done to base to make mine.
func mergeList(base, ours, mine ListState) ListState {
	out := ours
	if mine.Name != base.Name {
		out.Name = mine.Name
	}
	if mine.Icon != base.Icon {
		out.Icon = mine.Icon
	}
	if mine.Color != base.Color {
		out.Color = mine.Color
	}
	if mine.Position != base.Position {
		out.Position = mine.Position
	}
	if slices.Equal(base.Items, ours.Items) {
		out.Items = mine.Items
		return out
	}
	inBase, inOurs, inMine := setOf(base.Items), setOf(ours.Items), setOf(mine.Items)
	// ours without what was taken out of mine, and mine without what was taken
	// out of ours.
	left := only(ours.Items, func(id string) bool { return inMine[id] || !inBase[id] })
	right := only(mine.Items, func(id string) bool { return inOurs[id] || !inBase[id] })
	stayed := func(ids []string) []string {
		return only(ids, func(id string) bool { return inBase[id] && inOurs[id] && inMine[id] })
	}
	if slices.Equal(stayed(mine.Items), stayed(base.Items)) {
		out.Items = addItems(left, right)
	} else { // mine was put in another order
		out.Items = addItems(right, left)
	}
	return out
}

// addItems puts what only from has into to, each after the one it follows in
// from. What is at the end of from goes to the end.
func addItems(to, from []string) []string {
	out, have := slices.Clone(to), setOf(to)
	last := -1 // of from, the last one that to has too
	for i, id := range from {
		if have[id] {
			last = i
		}
	}
	for i, id := range from {
		switch {
		case have[id]:
		case i > last:
			out = append(out, id)
		case i == 0:
			out = slices.Insert(out, 0, id)
		default:
			out = slices.Insert(out, slices.Index(out, from[i-1])+1, id)
		}
	}
	return out
}

// baseOf is what the device had when it made mine out of it.
//
// Between a sync and what the device sends next it isn't sure that it has what
// the sync brought: SpinRack leaves a list alone while a change to it waits to be
// sent, and sends that again when the answer was lost. So something new that mine
// lacks wasn't surely taken out there, and stays in the list.
func baseOf(has ListState, before *ListState, mine ListState) ListState {
	if before == nil {
		return has
	}
	base := has
	inMine, inHas, inBefore := setOf(mine.Items), setOf(has.Items), setOf(before.Items)
	base.Items = only(has.Items, func(id string) bool { return inMine[id] || inBefore[id] })
	for _, id := range before.Items {
		if inMine[id] && !inHas[id] { // taken out elsewhere, which mine doesn't know
			base.Items = append(base.Items, id)
		}
	}
	if mine.Name == before.Name {
		base.Name = mine.Name
	}
	if mine.Icon == before.Icon {
		base.Icon = mine.Icon
	}
	if mine.Color == before.Color {
		base.Color = mine.Color
	}
	if mine.Position == before.Position {
		base.Position = mine.Position
	}
	return base
}

// ListFrom says who sent a list, and what it had before it changed it.
type ListFrom struct {
	Device string     // "" = can't tell: the list replaces ours
	Base   *ListState // nil = the device doesn't say
}

// mergeFromTx works out what a list is after a device sent mine. ours is nil for
// a new one. shown is the name an item goes by on devices.
func mergeFromTx(tx *sql.Tx, kind, id string, from ListFrom, ours *ListState, mine ListState, shown func(string) string) (ListState, error) {
	mine = mine.mapped(shown)
	var deleted bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM lists_deleted WHERE kind = ? AND list_id = ?)`, kind, id).Scan(&deleted); err != nil {
		return mine, err
	}
	if deleted {
		return mine, ErrListDeleted
	}
	out := mine
	if ours != nil && (from.Base != nil || from.Device != "") {
		were := ours.mapped(shown)
		var base ListState
		if from.Base != nil {
			base = from.Base.mapped(shown)
		} else {
			has, before, err := seenTx(tx, from.Device, kind, id)
			if err != nil {
				return mine, err
			}
			if has != nil { // else nothing is known of it, and nothing is taken out
				h := has.mapped(shown)
				if before != nil {
					b := before.mapped(shown)
					before = &b
				}
				base = baseOf(h, before, mine)
			}
		}
		out = mergeList(base, were, mine)
	}
	if from.Device == "" {
		return out, nil
	}
	return out, noteSeenTx(tx, from.Device, kind, id, mine)
}

func seenTx(tx *sql.Tx, device, kind, id string) (has, before *ListState, err error) {
	var h string
	var b sql.NullString
	err = tx.QueryRow(`SELECT has, before FROM list_seen WHERE device_id = ? AND kind = ? AND list_id = ?`, device, kind, id).Scan(&h, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	has = &ListState{}
	if err := json.Unmarshal([]byte(h), has); err != nil {
		return nil, nil, nil
	}
	if b.Valid {
		before = &ListState{}
		if err := json.Unmarshal([]byte(b.String), before); err != nil {
			before = nil
		}
	}
	return has, before, nil
}

// noteSeenTx notes that a device surely has a list like this.
func noteSeenTx(tx *sql.Tx, device, kind, id string, has ListState) error {
	b, err := json.Marshal(has)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO list_seen (device_id, kind, list_id, has) VALUES (?, ?, ?, ?)`, device, kind, id, string(b))
	return err
}

// SentLists is what one sync sends to a device.
type SentLists struct {
	Device string
	Since  int64                // the server_time it has, of the sync before
	At     int64                // the server_time of this one
	Queues map[string]ListState // by id
	Orders map[string]ListState
}

// NoteSentLists notes which lists a sync sends to a device, and that the one
// before arrived.
func (s *Store) NoteSentLists(sent SentLists) error {
	if sent.Device == "" {
		return nil
	}
	var waiting bool
	if err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM list_seen WHERE device_id = ? AND before IS NOT NULL AND sent_at <= ?)`,
		sent.Device, sent.Since).Scan(&waiting); err != nil {
		return err
	}
	if !waiting && len(sent.Queues)+len(sent.Orders) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE list_seen SET before = NULL WHERE device_id = ? AND before IS NOT NULL AND sent_at <= ?`, sent.Device, sent.Since); err != nil {
		return err
	}
	for kind, lists := range map[string]map[string]ListState{listQueue: sent.Queues, listOrder: sent.Orders} {
		for id, now := range lists {
			has, before, err := seenTx(tx, sent.Device, kind, id)
			if err != nil {
				return err
			}
			switch {
			case has == nil:
				if err := noteSeenTx(tx, sent.Device, kind, id, now); err != nil {
					return err
				}
				continue
			case has.same(now):
				continue // sent again: a sync overlaps the one before
			case before == nil:
				before = has
			}
			h, err := json.Marshal(now)
			if err != nil {
				return err
			}
			b, err := json.Marshal(before)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE list_seen SET has = ?, before = ?, sent_at = ? WHERE device_id = ? AND kind = ? AND list_id = ?`,
				string(h), string(b), sent.At, sent.Device, kind, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func deleteListTx(tx *sql.Tx, kind, id string, at int64) error {
	if _, err := tx.Exec(`DELETE FROM list_seen WHERE kind = ? AND list_id = ?`, kind, id); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO lists_deleted (kind, list_id, at) VALUES (?, ?, ?)`, kind, id, at)
	return err
}

// seedListsSeen is for a library from before list_seen: a device that was here
// after a list last changed has that list.
func seedListsSeen(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	type list struct {
		kind, id string
		at       int64
		state    ListState
	}
	var lists []list
	read := func(kind, q, items string) error {
		rows, err := tx.Query(q)
		if err != nil {
			return err
		}
		var some []list
		for rows.Next() {
			l := list{kind: kind}
			if err := rows.Scan(&l.id, &l.state.Name, &l.state.Icon, &l.state.Color, &l.state.Position, &l.at); err != nil {
				rows.Close()
				return err
			}
			some = append(some, l)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, l := range some {
			if l.state.Items, err = idsTx(tx, items, l.id); err != nil {
				return err
			}
			lists = append(lists, l)
		}
		return nil
	}
	if err := read(listQueue, `SELECT id, name, icon, color, position, CAST(strftime('%s', updated_at) AS INTEGER) FROM queues`, queueItems); err != nil {
		return err
	}
	if err := read(listOrder, `SELECT id, name, '', '', 0, CAST(strftime('%s', updated_at) AS INTEGER) FROM story_arcs WHERE source = 'user'`, orderItems); err != nil {
		return err
	}
	for _, l := range lists {
		// A minute more: last_seen is noted once a minute.
		devices, err := idsTx(tx, `SELECT id FROM devices_seen WHERE last_seen > ? AND id NOT LIKE 'ua:%'`, (l.at+60)*1000)
		if err != nil {
			return err
		}
		for _, d := range devices {
			if err := noteSeenTx(tx, d, l.kind, l.id, l.state); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func idsTx(tx *sql.Tx, q string, args ...any) ([]string, error) {
	rows, err := tx.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
