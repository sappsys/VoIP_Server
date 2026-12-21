package store

import (
	"database/sql"
	"time"
)

// VoicemailMessage is a message in the mailbox of an extension. File is the name of
// the recording in the mailbox's directory.
type VoicemailMessage struct {
	ID         int64
	Mailbox    string
	Caller     string
	CallerName string
	CreatedAt  time.Time
	Seconds    int
	File       string
	Heard      bool
}

const voicemailColumns = `id, mailbox, caller, caller_name, created_at, seconds, file, heard`

func scanVoicemail(scan func(...any) error) (VoicemailMessage, error) {
	var m VoicemailMessage
	var at string
	err := scan(&m.ID, &m.Mailbox, &m.Caller, &m.CallerName, &at, &m.Seconds, &m.File, &m.Heard)
	m.CreatedAt, _ = time.Parse(time.RFC3339, at)
	return m, err
}

func (s *Store) AddVoicemail(m VoicemailMessage) error {
	_, err := s.db.Exec(`INSERT INTO voicemail_messages(mailbox, caller, caller_name, created_at, seconds, file) VALUES(?,?,?,?,?,?)`,
		m.Mailbox, m.Caller, m.CallerName, m.CreatedAt.UTC().Format(time.RFC3339), m.Seconds, m.File)
	return err
}

// ListVoicemail returns the messages of a mailbox, oldest first.
func (s *Store) ListVoicemail(mailbox string) ([]VoicemailMessage, error) {
	rows, err := s.db.Query(`SELECT `+voicemailColumns+` FROM voicemail_messages WHERE mailbox=? ORDER BY id`, mailbox)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []VoicemailMessage
	for rows.Next() {
		m, err := scanVoicemail(rows.Scan)
		if err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

// GetVoicemail returns a message, or nil if there is none with this ID.
func (s *Store) GetVoicemail(id int64) (*VoicemailMessage, error) {
	m, err := scanVoicemail(s.db.QueryRow(`SELECT `+voicemailColumns+` FROM voicemail_messages WHERE id=?`, id).Scan)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) SetVoicemailHeard(id int64, heard bool) error {
	_, err := s.db.Exec(`UPDATE voicemail_messages SET heard=? WHERE id=?`, heard, id)
	return err
}

func (s *Store) DeleteVoicemail(id int64) error {
	_, err := s.db.Exec(`DELETE FROM voicemail_messages WHERE id=?`, id)
	return err
}

// CountVoicemail returns how many messages of a mailbox are new and heard.
func (s *Store) CountVoicemail(mailbox string) (fresh, heard int, err error) {
	err = s.db.QueryRow(`SELECT COUNT(CASE WHEN heard=0 THEN 1 END), COUNT(CASE WHEN heard<>0 THEN 1 END)
		FROM voicemail_messages WHERE mailbox=?`, mailbox).Scan(&fresh, &heard)
	return fresh, heard, err
}

// Recording is a recorded call. File is its name in the recordings directory.
type Recording struct {
	ID        int64
	Caller    string
	Callee    string
	TrunkName string
	StartedAt time.Time
	Seconds   int
	File      string
	CallLogID int64 // the call log entry it belongs to, 0 if unknown
}

const recordingColumns = `id, caller, callee, trunk_name, started_at, seconds, file, call_log_id`

func scanRecording(scan func(...any) error) (Recording, error) {
	var r Recording
	var at string
	err := scan(&r.ID, &r.Caller, &r.Callee, &r.TrunkName, &at, &r.Seconds, &r.File, &r.CallLogID)
	r.StartedAt, _ = time.Parse(time.RFC3339, at)
	return r, err
}

func (s *Store) AddRecording(r Recording) error {
	_, err := s.db.Exec(`INSERT INTO recordings(caller, callee, trunk_name, started_at, seconds, file, call_log_id) VALUES(?,?,?,?,?,?,?)`,
		r.Caller, r.Callee, r.TrunkName, r.StartedAt.UTC().Format(time.RFC3339), r.Seconds, r.File, r.CallLogID)
	return err
}

// ListRecordings returns the recorded calls, newest first.
func (s *Store) ListRecordings(limit int) ([]Recording, error) {
	return s.queryRecordings(`ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
}

// RecordingsBefore returns the recordings of calls that started before t.
func (s *Store) RecordingsBefore(t time.Time) ([]Recording, error) {
	return s.queryRecordings(`WHERE started_at<?`, t.UTC().Format(time.RFC3339))
}

func (s *Store) queryRecordings(rest string, args ...any) ([]Recording, error) {
	rows, err := s.db.Query(`SELECT `+recordingColumns+` FROM recordings `+rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Recording
	for rows.Next() {
		r, err := scanRecording(rows.Scan)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// GetRecording returns a recording, or nil if there is none with this ID.
func (s *Store) GetRecording(id int64) (*Recording, error) {
	r, err := scanRecording(s.db.QueryRow(`SELECT `+recordingColumns+` FROM recordings WHERE id=?`, id).Scan)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) DeleteRecording(id int64) error {
	_, err := s.db.Exec(`DELETE FROM recordings WHERE id=?`, id)
	return err
}
