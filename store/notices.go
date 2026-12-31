package store

import "time"

// Notice tells the user what LCS did by itself about a damaged file.
type Notice struct {
	ID    int64     `json:"id"`
	Kind  string    `json:"kind"` // NoticeLibrary or NoticeSettings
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

// Notices lists those of the last month, newest first; never nil.
func (s *Store) Notices() ([]Notice, error) {
	rows, err := s.db.Query(`SELECT id, kind, at, title, text FROM notices WHERE at > ? ORDER BY id DESC`,
		time.Now().Add(-noticesFor).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Notice{}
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
	_, err := s.db.Exec(`DELETE FROM notices WHERE id = ?`, id)
	return err
}
