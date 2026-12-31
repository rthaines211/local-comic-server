package store

import (
	"database/sql"
	"fmt"
	"time"
)

// A device that connected from the internet without encryption. Whoever is on the
// way can read the password then, which the owner of the library has to know.

const (
	NoticeOutside = "outside_connection"

	outsideNotice = -1 << 40 // its id: there is only one, whatever the addresses
)

// NoteOutside notes a visit from address, of the device that calls itself device.
func (s *Store) NoteOutside(address, device string, at time.Time) error {
	_, err := s.db.Exec(`INSERT INTO outside_visit (one, address, device, at) VALUES (1, ?, ?, ?)
		ON CONFLICT(one) DO UPDATE SET address = excluded.address, device = excluded.device, at = excluded.at`,
		address, device, at.UnixMilli())
	return err
}

// outsideNotices tells of the last visit. After an OK it stays away for as long
// as a notice is shown, and comes back when it still goes on then: a phone has
// another address each day, and one who does this on purpose has read it.
func (s *Store) outsideNotices(now time.Time) ([]Notice, error) {
	var address, device string
	var at, hidden int64
	err := s.db.QueryRow(`SELECT address, device, at, hidden_at FROM outside_visit`).Scan(&address, &device, &at, &hidden)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	month := noticesFor.Milliseconds()
	if at < now.UnixMilli()-month || hidden > 0 && at < hidden+month {
		return nil, nil
	}
	n := Notice{ID: outsideNotice, Kind: NoticeOutside, At: time.UnixMilli(at), Title: "A device connected over the open internet"}
	if device != "" {
		address += " (" + device + ")"
	}
	n.Text = fmt.Sprintf("It came from %s, last on %s. Your password and comics travel unprotected that way, so others can read them. "+
		"Safer: use Tailscale on both devices, or put an https address in front of LCS. Then close LCS's port on your router and change the password.",
		address, n.At.Format("January 2 at 3:04 PM"))
	return []Notice{n}, nil
}

func (s *Store) forgetOutside(now time.Time) error {
	_, err := s.db.Exec(`UPDATE outside_visit SET hidden_at = ?`, now.UnixMilli())
	return err
}
