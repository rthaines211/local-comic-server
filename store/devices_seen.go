package store

import "time"

// SeenDevice is a client that has made an authenticated request.
type SeenDevice struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	UserAgent string    `json:"user_agent"`
	IP        string    `json:"ip"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// TouchDevice upserts a device, keeping its first_seen. SpinRack doesn't say
// its name on every request, and one without it arrives with the user agent as
// the name: that must not take the place of the name it gave before.
func (s *Store) TouchDevice(d SeenDevice) error {
	_, err := s.db.Exec(`INSERT INTO devices_seen(id, name, user_agent, ip, first_seen, last_seen) VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = CASE WHEN excluded.name = excluded.user_agent AND devices_seen.name <> devices_seen.user_agent
				THEN devices_seen.name ELSE excluded.name END,
			user_agent = excluded.user_agent,
			ip = excluded.ip, last_seen = excluded.last_seen`,
		d.ID, d.Name, d.UserAgent, d.IP, d.FirstSeen.UnixMilli(), d.LastSeen.UnixMilli())
	return err
}

// ForgetDevice takes a device off the list, and what it read last. Its reading
// places are the library's and stay.
func (s *Store) ForgetDevice(id string) error {
	if _, err := s.db.Exec(`DELETE FROM devices_seen WHERE id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM device_reading WHERE device_id = ?`, id)
	return err
}

// ListSeenDevices returns devices, most recently seen first.
func (s *Store) ListSeenDevices() ([]SeenDevice, error) {
	rows, err := s.db.Query(`SELECT id, name, user_agent, ip, first_seen, last_seen FROM devices_seen ORDER BY last_seen DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeenDevice{}
	for rows.Next() {
		var d SeenDevice
		var first, last int64
		if err := rows.Scan(&d.ID, &d.Name, &d.UserAgent, &d.IP, &first, &last); err != nil {
			return nil, err
		}
		d.FirstSeen, d.LastSeen = time.UnixMilli(first), time.UnixMilli(last)
		out = append(out, d)
	}
	return out, rows.Err()
}
