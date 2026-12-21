package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// Attendant answers a call with a greeting and connects the caller according to the
// key pressed ("press 1 for sales"). Its greeting is a file named after its number.
type Attendant struct {
	ID         int64
	Name       string
	Number     string // 700-799
	DirectDial bool   // callers may also dial an extension or a group
	// TimeoutSeconds is how long to wait for a key after the greeting, and
	// TimeoutTarget who gets callers that press none (empty: ask again, then hang up).
	TimeoutSeconds int
	TimeoutTarget  string
	Enabled        bool
	Keys           map[string]string // 0-9, * and # to the number to connect to
}

// AttendantKeys are the keys a menu can use, in the order they are shown.
const AttendantKeys = "1234567890*#"

func (s *Store) ListAttendants() ([]Attendant, error) {
	return s.queryAttendants(`ORDER BY number`)
}

func (s *Store) GetAttendant(id int64) (*Attendant, error) {
	return firstAttendant(s.queryAttendants(`WHERE id=?`, id))
}

func (s *Store) GetAttendantByNumber(number string) (*Attendant, error) {
	return firstAttendant(s.queryAttendants(`WHERE number=?`, number))
}

func firstAttendant(list []Attendant, err error) (*Attendant, error) {
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func (s *Store) queryAttendants(rest string, args ...any) ([]Attendant, error) {
	rows, err := s.db.Query(`SELECT id, name, number, direct_dial, timeout_seconds, timeout_target, enabled FROM attendants `+rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Attendant
	for rows.Next() {
		a := Attendant{Keys: map[string]string{}}
		if err := rows.Scan(&a.ID, &a.Name, &a.Number, &a.DirectDial, &a.TimeoutSeconds, &a.TimeoutTarget, &a.Enabled); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close() // the store has a single connection
	for i := range list {
		if err := s.loadAttendantKeys(&list[i]); err != nil {
			return nil, err
		}
	}
	return list, nil
}

func (s *Store) loadAttendantKeys(a *Attendant) error {
	rows, err := s.db.Query(`SELECT key, target FROM attendant_keys WHERE attendant_id=?`, a.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k, t string
		if err := rows.Scan(&k, &t); err != nil {
			return err
		}
		a.Keys[k] = t
	}
	return rows.Err()
}

// SaveAttendant stores a new attendant (ID 0) or changes one. The number of an
// existing attendant is not changed.
func (s *Store) SaveAttendant(a Attendant) error {
	if a.TimeoutSeconds <= 0 {
		a.TimeoutSeconds = 5
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var res sql.Result
	if a.ID == 0 {
		res, err = tx.Exec(`INSERT INTO attendants(name, number, direct_dial, timeout_seconds, timeout_target, enabled) VALUES(?,?,?,?,?,?)`,
			a.Name, a.Number, a.DirectDial, a.TimeoutSeconds, a.TimeoutTarget, a.Enabled)
		if err != nil && strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("there is already a menu with the number %s", a.Number)
		}
		if err == nil {
			a.ID, err = res.LastInsertId()
		}
	} else {
		_, err = tx.Exec(`UPDATE attendants SET name=?, direct_dial=?, timeout_seconds=?, timeout_target=?, enabled=? WHERE id=?`,
			a.Name, a.DirectDial, a.TimeoutSeconds, a.TimeoutTarget, a.Enabled, a.ID)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM attendant_keys WHERE attendant_id=?`, a.ID); err != nil {
		return err
	}
	for k, target := range a.Keys {
		if len(k) != 1 || !strings.Contains(AttendantKeys, k) || target == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO attendant_keys(attendant_id, key, target) VALUES(?,?,?)`, a.ID, k, target); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteAttendant(id int64) error {
	if _, err := s.db.Exec(`DELETE FROM attendant_keys WHERE attendant_id=?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM attendants WHERE id=?`, id)
	return err
}
