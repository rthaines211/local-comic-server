package store

import (
	"fmt"
	"time"
)

// A device that came with a wrong password. Its address is told to the owner of
// the library, who can then spot a stranger, or an iPad left with the old one.

const (
	NoticeSignIn = "wrong_password"

	wrongToTell   = 3                // different wrong passwords; fewer is someone mistyping
	stuckToTell   = 10 * time.Minute // the same wrong one for this long is a device left behind
	forgetWrong   = 24 * time.Hour   // without another
	keptAddresses = 100
	toldAddresses = 5
)

// NoteWrongPassword notes one from address. another is false for a password that
// address tried before. device is what it calls itself, for people to read; key
// is for telling later whether it is the same device that has the right one.
func (s *Store) NoteWrongPassword(address, device, key string, another bool, at time.Time) error {
	n := 0
	if another {
		n = 1
	}
	now := at.UnixMilli()
	_, err := s.db.Exec(`
		INSERT INTO failed_signins (address, device, device_key, wrong, first_at, last_at) VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT(address) DO UPDATE SET
			wrong    = CASE WHEN last_at < ? THEN 1 ELSE wrong + ? END,
			first_at = CASE WHEN last_at < ? THEN excluded.first_at ELSE first_at END,
			device = excluded.device, device_key = excluded.device_key,
			last_at = excluded.last_at, got_in_at = 0`,
		address, device, key, now, now, now-forgetWrong.Milliseconds(), n, now-forgetWrong.Milliseconds())
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM failed_signins WHERE last_at < ? OR id NOT IN
		(SELECT id FROM failed_signins ORDER BY last_at DESC, id DESC LIMIT ?)`, now-noticesFor.Milliseconds(), keptAddresses)
	return err
}

// NoteRightPassword notes that a device noted above has the right one now. A few
// wrong ones before that are forgotten; after many it matters that it got in.
func (s *Store) NoteRightPassword(address, key string, at time.Time) error {
	if _, err := s.db.Exec(`DELETE FROM failed_signins WHERE address = ? AND device_key = ? AND wrong < ?`,
		address, key, wrongToTell); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE failed_signins SET got_in_at = ? WHERE address = ? AND device_key = ? AND got_in_at = 0`,
		at.UnixMilli(), address, key)
	return err
}

// signInNotices tells of the devices worth telling about, newest first. Their
// ids are negative, so that ForgetNotice knows them from the others.
func (s *Store) signInNotices(now time.Time) ([]Notice, error) {
	rows, err := s.db.Query(`SELECT id, address, device, wrong, last_at, got_in_at FROM failed_signins
		WHERE last_at > ? AND (wrong >= ? OR last_at - first_at >= ?)
		ORDER BY last_at DESC, id DESC LIMIT ?`,
		now.Add(-noticesFor).UnixMilli(), wrongToTell, stuckToTell.Milliseconds(), toldAddresses)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notice
	for rows.Next() {
		var id, last, gotIn int64
		var address, device string
		var wrong int
		if err := rows.Scan(&id, &address, &device, &wrong, &last, &gotIn); err != nil {
			return nil, err
		}
		n := Notice{ID: -id, Kind: NoticeSignIn, At: time.UnixMilli(last)}
		from := address
		if device != "" {
			from += " (" + device + ")"
		}
		when := n.At.Format("January 2 at 3:04 PM")
		if wrong >= wrongToTell {
			n.Title = "Someone tried wrong passwords"
			n.Text = fmt.Sprintf("%d wrong passwords came from %s, the last on %s.", wrong, from, when)
		} else {
			n.Title = "A device keeps using a wrong password"
			n.Text = fmt.Sprintf("It is at %s, and last tried on %s.", from, when)
		}
		if gotIn > 0 {
			n.Text += " After that the same device had the right one."
		} else {
			n.Text += " If it's yours, type the right password there."
		}
		n.Text += " If you don't know it, change the password."
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) forgetSignIn(id int64) error {
	_, err := s.db.Exec(`DELETE FROM failed_signins WHERE id = ?`, id)
	return err
}
