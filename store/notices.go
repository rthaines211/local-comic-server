package store

import "time"

// Notice tells the user what LCS did by itself about a damaged file, or what it
// found that only they can do something about.
type Notice struct {
	ID    int64     `json:"id"`
	Kind  string    `json:"kind"` // NoticeLibrary, NoticeSettings, NoticeDamage, NoticeSignIn, NoticeOutside or NoticeElsewhere
	At    time.Time `json:"at"`
	Title string    `json:"title"`
	Text  string    `json:"text"`
}

const (
	NoticeLibrary  = "library_damaged"
	NoticeSettings = "settings_damaged"
)

// noticesFor is how long a notice nobody dismissed is shown.
const noticesFor = 30 * 24 * time.Hour

func (s *Store) AddNotice(n Notice) error {
	_, err := s.db.Exec(`INSERT INTO notices (kind, at, title, text) VALUES (?, ?, ?, ?)`,
		n.Kind, n.At.UnixMilli(), n.Title, n.Text)
	return err
}

// Notices lists those of the last month, first the damage that is still there,
// then newest first; never nil. A damaged library may give no other.
func (s *Store) Notices() ([]Notice, error) {
	out := []Notice{}
	damage := s.damage.Load()
	if damage != nil {
		out = append(out, *damage)
	}
	out = append(out, s.elsewhereNotices(time.Now())...)
	kept, err := s.keptNotices()
	if err == nil {
		out = append(out, kept...)
		kept, err = s.signInNotices(time.Now())
		out = append(out, kept...)
	}
	if err == nil {
		kept, err = s.outsideNotices(time.Now())
		out = append(out, kept...)
	}
	if damage != nil {
		err = nil
	}
	return out, err
}

func (s *Store) keptNotices() ([]Notice, error) {
	rows, err := s.db.Query(`SELECT id, kind, at, title, text FROM notices WHERE at > ? ORDER BY id DESC`,
		time.Now().Add(-noticesFor).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notice
	for rows.Next() {
		var n Notice
		var at int64
		if err := rows.Scan(&n.ID, &n.Kind, &at, &n.Title, &n.Text); err != nil {
			return nil, err
		}
		n.At = time.UnixMilli(at)
		out = append(out, n)
	}
	return out, rows.Err()
}

// ForgetNotice drops a notice the user has read.
func (s *Store) ForgetNotice(id int64) error {
	if id == damageNotice {
		s.damage.Store(nil) // until the next night
		return nil
	}
	if id == elsewhereNotice {
		s.forgetElsewhere(time.Now())
		return nil
	}
	if id == outsideNotice {
		return s.forgetOutside(time.Now())
	}
	if id < 0 {
		return s.forgetSignIn(-id)
	}
	_, err := s.db.Exec(`DELETE FROM notices WHERE id = ?`, id)
	return err
}
