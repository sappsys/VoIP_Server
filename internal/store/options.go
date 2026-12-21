package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sappsys/VoIP_Server/internal/hours"
)

// Options are the settings changed in the web UI that are not per user.
type Options struct {
	// AnnounceRecording tells both parties before a call is recorded.
	AnnounceRecording bool `json:"announce_recording"`
	RecordingDays     int  `json:"recording_days"` // delete after; 0 = never

	BlockWithheld bool `json:"block_withheld"`

	GuardFailures     int      `json:"guard_failures"` // 0 = never block
	GuardMinutes      int      `json:"guard_minutes"`
	GuardBlockMinutes int      `json:"guard_block_minutes"`
	GuardNever        []string `json:"guard_never"`

	AlertAfterMinutes int      `json:"alert_after_minutes"`
	AlertWebhook      string   `json:"alert_webhook"`
	AlertExtensions   []string `json:"alert_extensions"`

	// EmergencyTrunk is the ID of the trunk that emergency calls try first; 0 = none.
	EmergencyTrunk int `json:"emergency_trunk"`

	HoursEnabled bool   `json:"hours_enabled"`
	HoursMode    string `json:"hours_mode"`
}

func defaultOptions() Options {
	return Options{
		AnnounceRecording: true,
		RecordingDays:     90,
		GuardFailures:     10,
		GuardMinutes:      10,
		GuardBlockMinutes: 60,
		AlertAfterMinutes: 2,
		HoursMode:         hours.Auto,
	}
}

// Options returns the stored settings, with defaults for what was never set.
func (s *Store) Options() (Options, error) {
	o := defaultOptions()
	var raw string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key='options'`).Scan(&raw)
	if err == sql.ErrNoRows {
		return o, nil
	}
	if err != nil {
		return o, err
	}
	err = json.Unmarshal([]byte(raw), &o)
	return o, err
}

// UpdateOptions lets change edit the settings and stores the result.
func (s *Store) UpdateOptions(change func(*Options)) error {
	s.optionsMu.Lock()
	defer s.optionsMu.Unlock()
	o, err := s.Options()
	if err != nil {
		return err
	}
	change(&o)
	raw, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO settings(key, value) VALUES('options', ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(raw))
	return err
}

// Timetable returns the opening hours.
func (s *Store) Timetable() (hours.Timetable, error) {
	o, err := s.Options()
	if err != nil {
		return hours.Timetable{}, err
	}
	tt := hours.Timetable{Enabled: o.HoursEnabled, Mode: o.HoursMode}
	rows, err := s.db.Query(`SELECT weekday, spans FROM opening_hours`)
	if err != nil {
		return tt, err
	}
	defer rows.Close()
	for rows.Next() {
		var day int
		var spans string
		if err := rows.Scan(&day, &spans); err != nil {
			return tt, err
		}
		if day >= 0 && day < 7 {
			tt.Week[day] = spans
		}
	}
	if err := rows.Err(); err != nil {
		return tt, err
	}
	rows.Close() // the store has a single connection
	tt.Holidays, err = s.listHolidays()
	return tt, err
}

func (s *Store) listHolidays() ([]hours.Holiday, error) {
	rows, err := s.db.Query(`SELECT id, from_day, to_day, name FROM holidays ORDER BY from_day, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []hours.Holiday
	for rows.Next() {
		var h hours.Holiday
		if err := rows.Scan(&h.ID, &h.From, &h.To, &h.Name); err != nil {
			return nil, err
		}
		list = append(list, h)
	}
	return list, rows.Err()
}

// SaveOpeningHours replaces the weekly timetable.
func (s *Store) SaveOpeningHours(week [7]string) error {
	for day, spans := range week {
		if _, err := hours.ParseDay(spans); err != nil {
			return fmt.Errorf("%s: %w", time.Weekday(day), err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for day, spans := range week {
		if _, err := tx.Exec(`INSERT INTO opening_hours(weekday, spans) VALUES(?,?)
			ON CONFLICT(weekday) DO UPDATE SET spans=excluded.spans`, day, spans); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AddHoliday adds days on which the business is closed. An empty To is a single day.
func (s *Store) AddHoliday(h hours.Holiday) error {
	if h.To == "" {
		h.To = h.From
	}
	for _, d := range []string{h.From, h.To} {
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return fmt.Errorf("%q is not a date", d)
		}
	}
	if h.To < h.From {
		return fmt.Errorf("the last day is before the first")
	}
	_, err := s.db.Exec(`INSERT INTO holidays(from_day, to_day, name) VALUES(?,?,?)`, h.From, h.To, h.Name)
	return err
}

func (s *Store) DeleteHoliday(id int64) error {
	_, err := s.db.Exec(`DELETE FROM holidays WHERE id=?`, id)
	return err
}

// BlockedCaller is a number whose calls from outside are refused. A trailing *
// stands for every number that starts like it.
type BlockedCaller struct {
	ID     int64
	Number string
	Note   string
	Since  time.Time
}

func (s *Store) ListBlockedCallers() ([]BlockedCaller, error) {
	rows, err := s.db.Query(`SELECT id, number, note, created_at FROM blocked_callers ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []BlockedCaller
	for rows.Next() {
		var b BlockedCaller
		var at string
		if err := rows.Scan(&b.ID, &b.Number, &b.Note, &at); err != nil {
			return nil, err
		}
		b.Since, _ = time.Parse(time.RFC3339, at)
		list = append(list, b)
	}
	return list, rows.Err()
}

func (s *Store) BlockCaller(number, note string) error {
	_, err := s.db.Exec(`INSERT INTO blocked_callers(number, note, created_at) VALUES(?,?,?)
		ON CONFLICT(number) DO NOTHING`, number, note, time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *Store) UnblockCaller(id int64) error {
	_, err := s.db.Exec(`DELETE FROM blocked_callers WHERE id=?`, id)
	return err
}
