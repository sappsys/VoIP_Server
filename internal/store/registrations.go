package store

import "time"

// Registration is where a phone was last registered. Registrations are kept so that
// phones can be called right after a restart: many register only once an hour.
type Registration struct {
	Extension string
	Contact   string // SIP URI
	Source    string // address the REGISTER came from
	Expires   time.Time
	Granted   time.Duration
}

// SaveRegistrations replaces the stored registrations.
func (s *Store) SaveRegistrations(list []Registration) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM registrations`); err != nil {
		return err
	}
	for _, r := range list {
		if _, err := tx.Exec(`INSERT INTO registrations(extension, contact, source, expires_at, granted_seconds) VALUES(?,?,?,?,?)`,
			r.Extension, r.Contact, r.Source, r.Expires.Unix(), int64(r.Granted/time.Second)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LoadRegistrations returns the stored registrations, oldest first per extension.
func (s *Store) LoadRegistrations() ([]Registration, error) {
	rows, err := s.db.Query(`SELECT extension, contact, source, expires_at, granted_seconds FROM registrations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Registration
	for rows.Next() {
		var r Registration
		var expires, granted int64
		if err := rows.Scan(&r.Extension, &r.Contact, &r.Source, &expires, &granted); err != nil {
			return nil, err
		}
		r.Expires, r.Granted = time.Unix(expires, 0), time.Duration(granted)*time.Second
		out = append(out, r)
	}
	return out, rows.Err()
}
