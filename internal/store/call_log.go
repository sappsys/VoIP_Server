package store

import (
	"strings"
	"time"
)

// CallLogEntry is one row in the call audit log.
type CallLogEntry struct {
	ID          int64
	StartedAt   time.Time
	Caller      string
	Callee      string
	CallerName  string
	Direction   string // internal, inbound-trunk, outbound-trunk
	TrunkName   string
	TrunkPrefix string
	Result      string // how it ended, see ResultAnswered; empty while it lasts
	Seconds     int    // talk time
}

// Results of a call.
const (
	ResultAnswered    = "answered"
	ResultUnanswered  = "not answered"
	ResultVoicemail   = "voicemail"
	ResultBlocked     = "blocked"
	ResultRefused     = "not allowed"
	ResultWrongNumber = "wrong number"
	ResultBusy        = "busy"
)

// ExtensionHistory holds per-extension redial/return state.
type ExtensionHistory struct {
	Extension  string
	LastDialed string
	LastCaller string
}

// LogCall appends a call record to the audit log and returns its ID.
func (s *Store) LogCall(e CallLogEntry) (int64, error) {
	if e.StartedAt.IsZero() {
		e.StartedAt = time.Now().UTC()
	}
	if e.Direction == "" {
		e.Direction = "internal"
	}
	res, err := s.db.Exec(`INSERT INTO call_log(started_at, caller, callee, caller_name, direction, trunk_name, trunk_prefix, result, seconds)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		e.StartedAt.UTC().Format(time.RFC3339), e.Caller, e.Callee, e.CallerName, e.Direction, e.TrunkName, e.TrunkPrefix, e.Result, e.Seconds)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// FinishCall records how a logged call ended.
func (s *Store) FinishCall(id int64, result string, seconds int) error {
	_, err := s.db.Exec(`UPDATE call_log SET result=?, seconds=? WHERE id=?`, result, seconds, id)
	return err
}

// CallFilter selects call log entries. Empty fields select everything.
type CallFilter struct {
	Text      string // part of a number or name
	Direction string
	Result    string
	From, To  time.Time // From <= started < To
}

func (f CallFilter) where() (string, []any) {
	cond, args := []string{"1=1"}, []any{}
	add := func(c string, a ...any) { cond, args = append(cond, c), append(args, a...) }
	if t := strings.TrimSpace(f.Text); t != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(t) + "%"
		add(`(caller LIKE ? ESCAPE '\' OR callee LIKE ? ESCAPE '\' OR caller_name LIKE ? ESCAPE '\' OR trunk_name LIKE ? ESCAPE '\')`, like, like, like, like)
	}
	if f.Direction != "" {
		add("direction=?", f.Direction)
	}
	if f.Result != "" {
		add("result=?", f.Result)
	}
	if !f.From.IsZero() {
		add("started_at>=?", f.From.UTC().Format(time.RFC3339))
	}
	if !f.To.IsZero() {
		add("started_at<?", f.To.UTC().Format(time.RFC3339))
	}
	return strings.Join(cond, " AND "), args
}

// CountCalls counts the entries a filter selects.
func (s *Store) CountCalls(f CallFilter) (int, error) {
	where, args := f.where()
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM call_log WHERE `+where, args...).Scan(&n)
	return n, err
}

// SearchCalls returns a page of the entries a filter selects, newest first. A
// negative limit returns all of them.
func (s *Store) SearchCalls(f CallFilter, limit, offset int) ([]CallLogEntry, error) {
	where, args := f.where()
	return s.queryCalls(`WHERE `+where+` ORDER BY started_at DESC, id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
}

// ListCallLog returns recent call log entries, newest first.
func (s *Store) ListCallLog(limit int) ([]CallLogEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	return s.queryCalls(`ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
}

func (s *Store) queryCalls(rest string, args ...any) ([]CallLogEntry, error) {
	rows, err := s.db.Query(`SELECT id, started_at, caller, callee, caller_name, direction, trunk_name, trunk_prefix, result, seconds
		FROM call_log `+rest, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CallLogEntry
	for rows.Next() {
		var e CallLogEntry
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.Caller, &e.Callee, &e.CallerName, &e.Direction, &e.TrunkName, &e.TrunkPrefix, &e.Result, &e.Seconds); err != nil {
			return nil, err
		}
		e.StartedAt, _ = time.Parse(time.RFC3339, ts)
		list = append(list, e)
	}
	return list, rows.Err()
}

// ListExtensionHistory returns last-dialed/last-caller for all extensions with history rows.
func (s *Store) ListExtensionHistory() ([]ExtensionHistory, error) {
	rows, err := s.db.Query(`SELECT extension, last_dialed, last_caller FROM extension_call_history ORDER BY extension`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []ExtensionHistory
	for rows.Next() {
		var h ExtensionHistory
		if err := rows.Scan(&h.Extension, &h.LastDialed, &h.LastCaller); err != nil {
			return nil, err
		}
		list = append(list, h)
	}
	return list, rows.Err()
}
