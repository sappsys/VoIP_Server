package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// handle is the open database. Restoring a backup replaces it while calls go on.
type handle struct{ atomic.Pointer[sql.DB] }

func newHandle(db *sql.DB) *handle {
	h := &handle{}
	h.Store(db)
	return h
}

func (h *handle) Exec(q string, args ...any) (sql.Result, error) { return h.Load().Exec(q, args...) }
func (h *handle) Query(q string, args ...any) (*sql.Rows, error) { return h.Load().Query(q, args...) }
func (h *handle) QueryRow(q string, args ...any) *sql.Row        { return h.Load().QueryRow(q, args...) }
func (h *handle) Begin() (*sql.Tx, error)                        { return h.Load().Begin() }
func (h *handle) Close() error                                   { return h.Load().Close() }

type Store struct {
	db        *handle
	optionsMu sync.Mutex // one change of Options at a time
}

type WebUser struct {
	ID           int64
	Username     string
	PasswordHash string
	Role         string
	Extension    string // whose voicemail a user without admin rights may open
}

type HuntGroup struct {
	ID                 int64
	Name               string
	Number             string
	Strategy           string
	RingTimeoutSeconds int
	Enabled            bool
	NoAnswer           string // number that gets calls nobody answers, or empty
	Voicemail          bool   // the group has a mailbox, shared by its members
	VoicemailPIN       string // asked from phones that are not members; empty = not asked
}

type Conference struct {
	ID              int64
	Name            string
	Number          string
	PINHash         string
	MaxParticipants int
	Enabled         bool
}

type PagingGroup struct {
	ID               int64
	Name             string
	Code             string
	Mode             string
	MulticastAddress string
	Channel          int
	Codec            string // of multicast pages: PageCodecPCMU or PageCodecG722
	Phones           string // whose paging format to use on channels other than 0, see package paging
	Enabled          bool
}

// Phones play a multicast page only in the codec they are set to.
const (
	PageCodecPCMU = "pcmu"
	PageCodecG722 = "g722"
)

type TrunkRoute struct {
	TrunkID     int
	RouteType   string // all, extension, group, or number (anything that can be dialled)
	RouteTarget string
	NoAnswer    string // number that gets calls nobody answers, or empty
	Closed      string // number that gets calls outside opening hours, ClosedNoAnswer, or empty
}

// ClosedNoAnswer as a trunk route's Closed leaves calls outside opening hours
// unanswered: no phone rings; the caller hears ringing for the ring timeout, then
// busy tone, as for an extension on do not disturb.
const ClosedNoAnswer = "no-answer"

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: newHandle(db)}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.seedDefaultAdmin(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS web_prefs (
  user_id INTEGER PRIMARY KEY,
  theme TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT '',
  refresh_seconds INTEGER NOT NULL DEFAULT 5
);
CREATE TABLE IF NOT EXISTS web_users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT 'admin',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS hunt_groups (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  number TEXT NOT NULL UNIQUE,
  strategy TEXT NOT NULL DEFAULT 'simultaneous',
  ring_timeout_seconds INTEGER NOT NULL DEFAULT 20,
  enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS hunt_group_members (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  group_id INTEGER NOT NULL,
  extension TEXT NOT NULL,
  priority INTEGER NOT NULL DEFAULT 0,
  FOREIGN KEY(group_id) REFERENCES hunt_groups(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS conferences (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  number TEXT NOT NULL UNIQUE,
  pin_hash TEXT NOT NULL DEFAULT '',
  max_participants INTEGER NOT NULL DEFAULT 16,
  enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS paging_groups (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  code TEXT NOT NULL UNIQUE,
  mode TEXT NOT NULL DEFAULT 'unicast',
  multicast_address TEXT NOT NULL DEFAULT '',
  channel INTEGER NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS paging_group_members (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  group_id INTEGER NOT NULL,
  extension TEXT NOT NULL,
  FOREIGN KEY(group_id) REFERENCES paging_groups(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS trunk_routes (
  trunk_id INTEGER PRIMARY KEY,
  route_type TEXT NOT NULL DEFAULT 'all',
  route_target TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS extension_call_history (
  extension TEXT PRIMARY KEY,
  last_dialed TEXT NOT NULL DEFAULT '',
  last_caller TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS phonebook_entries (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  number TEXT NOT NULL,
  label TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS call_log (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  started_at TEXT NOT NULL,
  caller TEXT NOT NULL,
  callee TEXT NOT NULL,
  caller_name TEXT NOT NULL DEFAULT '',
  direction TEXT NOT NULL DEFAULT 'internal',
  trunk_name TEXT NOT NULL DEFAULT '',
  trunk_prefix TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_call_log_started ON call_log(started_at DESC);
CREATE TABLE IF NOT EXISTS offline_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  recipient TEXT NOT NULL,
  sender TEXT NOT NULL,
  content_type TEXT NOT NULL DEFAULT 'text/plain',
  body BLOB NOT NULL,
  created_at TEXT NOT NULL,
  delivered_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_offline_pending ON offline_messages(recipient) WHERE delivered_at IS NULL;
CREATE TABLE IF NOT EXISTS registrations (
  id INTEGER PRIMARY KEY,
  extension TEXT NOT NULL,
  contact TEXT NOT NULL,
  source TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  granted_seconds INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS voicemail_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  mailbox TEXT NOT NULL,
  caller TEXT NOT NULL,
  caller_name TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  seconds INTEGER NOT NULL,
  file TEXT NOT NULL,
  heard INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_voicemail_mailbox ON voicemail_messages(mailbox, id);
CREATE TABLE IF NOT EXISTS recordings (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  caller TEXT NOT NULL,
  callee TEXT NOT NULL,
  trunk_name TEXT NOT NULL DEFAULT '',
  started_at TEXT NOT NULL,
  seconds INTEGER NOT NULL,
  file TEXT NOT NULL,
  call_log_id INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS attendants (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  number TEXT NOT NULL UNIQUE,
  direct_dial INTEGER NOT NULL DEFAULT 0,
  timeout_seconds INTEGER NOT NULL DEFAULT 5,
  timeout_target TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS attendant_keys (
  attendant_id INTEGER NOT NULL,
  key TEXT NOT NULL,
  target TEXT NOT NULL,
  PRIMARY KEY(attendant_id, key)
);
CREATE TABLE IF NOT EXISTS opening_hours (
  weekday INTEGER PRIMARY KEY,
  spans TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS holidays (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  from_day TEXT NOT NULL,
  to_day TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS blocked_callers (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  number TEXT NOT NULL UNIQUE,
  note TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	return s.migrateLegacy()
}

func (s *Store) migrateLegacy() error {
	alters := []string{
		`ALTER TABLE hunt_groups ADD COLUMN ring_timeout_seconds INTEGER NOT NULL DEFAULT 20`,
		`ALTER TABLE hunt_groups ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE conferences ADD COLUMN pin_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE conferences ADD COLUMN max_participants INTEGER NOT NULL DEFAULT 16`,
		`ALTER TABLE conferences ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE paging_groups ADD COLUMN mode TEXT NOT NULL DEFAULT 'unicast'`,
		`ALTER TABLE paging_groups ADD COLUMN multicast_address TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE paging_groups ADD COLUMN channel INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE paging_groups ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE web_users ADD COLUMN config_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE paging_groups ADD COLUMN codec TEXT NOT NULL DEFAULT 'pcmu'`,
		`ALTER TABLE paging_groups ADD COLUMN phones TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE web_prefs ADD COLUMN refresh_seconds INTEGER NOT NULL DEFAULT 5`,
		`ALTER TABLE call_log ADD COLUMN result TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE call_log ADD COLUMN seconds INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE trunk_routes ADD COLUMN no_answer TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE trunk_routes ADD COLUMN closed TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hunt_groups ADD COLUMN no_answer TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hunt_groups ADD COLUMN voicemail INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE hunt_groups ADD COLUMN voicemail_pin TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE web_users ADD COLUMN extension TEXT NOT NULL DEFAULT ''`,
	}
	for _, q := range alters {
		_, _ = s.db.Exec(q)
	}
	return nil
}

func (s *Store) seedDefaultAdmin() error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM web_users`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	hash, err := HashPassword("admin")
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO web_users(username, password_hash, role, created_at) VALUES(?,?,?,?)`,
		"admin", hash, "admin", time.Now().UTC().Format(time.RFC3339))
	return err
}

// SyncConfigUser applies a [[web.users]] entry. It does nothing if the entry is the
// one applied last time, so a password changed in the web UI survives a restart.
func (s *Store) SyncConfigUser(username, password, role string) error {
	sum := sha256.Sum256([]byte(role + "\x00" + password))
	entry := hex.EncodeToString(sum[:]) // bcrypt reads 72 bytes at most
	var applied string
	err := s.db.QueryRow(`SELECT config_hash FROM web_users WHERE username=?`, username).Scan(&applied)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if applied != "" && CheckPassword(applied, entry) {
		return nil
	}
	if applied, err = HashPassword(entry); err != nil {
		return err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	if err := s.UpsertWebUser(username, hash, role); err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE web_users SET config_hash=? WHERE username=?`, applied, username)
	return err
}

// Web users
func (s *Store) ListWebUsers() ([]WebUser, error) {
	rows, err := s.db.Query(`SELECT id, username, password_hash, role, extension FROM web_users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []WebUser
	for rows.Next() {
		var u WebUser
		if err := rows.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Extension); err != nil {
			return nil, err
		}
		list = append(list, u)
	}
	return list, rows.Err()
}

func (s *Store) GetWebUserByUsername(username string) (*WebUser, error) {
	var u WebUser
	err := s.db.QueryRow(`SELECT id, username, password_hash, role, extension FROM web_users WHERE username=?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Extension)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) GetWebUser(id int64) (*WebUser, error) {
	var u WebUser
	err := s.db.QueryRow(`SELECT id, username, password_hash, role, extension FROM web_users WHERE id=?`, id).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Extension)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) UpdateWebUser(id int64, username, role, passwordHash string) error {
	if passwordHash != "" {
		_, err := s.db.Exec(`UPDATE web_users SET username=?, role=?, password_hash=? WHERE id=?`,
			username, role, passwordHash, id)
		return err
	}
	_, err := s.db.Exec(`UPDATE web_users SET username=?, role=? WHERE id=?`, username, role, id)
	return err
}

func (s *Store) UpsertWebUser(username, passwordHash, role string) error {
	_, err := s.db.Exec(`INSERT INTO web_users(username, password_hash, role, created_at) VALUES(?,?,?,?)
		ON CONFLICT(username) DO UPDATE SET password_hash=excluded.password_hash, role=excluded.role`,
		username, passwordHash, role, time.Now().UTC().Format(time.RFC3339))
	return err
}

// SetWebUserExtension sets whose voicemail the user may open.
func (s *Store) SetWebUserExtension(username, extension string) error {
	_, err := s.db.Exec(`UPDATE web_users SET extension=? WHERE username=?`, extension, username)
	return err
}

func (s *Store) DeleteWebUser(id int64) error {
	if _, err := s.db.Exec(`DELETE FROM web_prefs WHERE user_id=?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM web_users WHERE id=?`, id)
	return err
}

// WebLook returns a user's theme and light/dark mode, empty if never chosen.
func (s *Store) WebLook(userID int64) (theme, mode string, err error) {
	err = s.db.QueryRow(`SELECT theme, mode FROM web_prefs WHERE user_id=?`, userID).Scan(&theme, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return theme, mode, err
}

func (s *Store) SetWebLook(userID int64, theme, mode string) error {
	_, err := s.db.Exec(`INSERT INTO web_prefs(user_id, theme, mode) VALUES(?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET theme=excluded.theme, mode=excluded.mode`, userID, theme, mode)
	return err
}

// DefaultWebRefresh is also the column default of web_prefs.refresh_seconds.
const DefaultWebRefresh = 5

// WebRefresh returns how often a user's live pages refresh, in seconds; 0 is never.
func (s *Store) WebRefresh(userID int64) (int, error) {
	n := DefaultWebRefresh
	err := s.db.QueryRow(`SELECT refresh_seconds FROM web_prefs WHERE user_id=?`, userID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return n, err
}

func (s *Store) SetWebRefresh(userID int64, seconds int) error {
	_, err := s.db.Exec(`INSERT INTO web_prefs(user_id, refresh_seconds) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET refresh_seconds=excluded.refresh_seconds`, userID, seconds)
	return err
}

// Hunt
func (s *Store) ListHuntGroups() ([]HuntGroup, error) {
	rows, err := s.db.Query(`SELECT id, name, number, strategy, ring_timeout_seconds, enabled, no_answer, voicemail, voicemail_pin FROM hunt_groups ORDER BY number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []HuntGroup
	for rows.Next() {
		var g HuntGroup
		var en int
		if err := rows.Scan(&g.ID, &g.Name, &g.Number, &g.Strategy, &g.RingTimeoutSeconds, &en, &g.NoAnswer, &g.Voicemail, &g.VoicemailPIN); err != nil {
			return nil, err
		}
		g.Enabled = en != 0
		list = append(list, g)
	}
	return list, rows.Err()
}

func (s *Store) GetHuntGroup(id int64) (*HuntGroup, error) {
	var g HuntGroup
	var en int
	err := s.db.QueryRow(`SELECT id, name, number, strategy, ring_timeout_seconds, enabled, no_answer, voicemail, voicemail_pin FROM hunt_groups WHERE id=?`, id).
		Scan(&g.ID, &g.Name, &g.Number, &g.Strategy, &g.RingTimeoutSeconds, &en, &g.NoAnswer, &g.Voicemail, &g.VoicemailPIN)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	g.Enabled = en != 0
	return &g, nil
}

func (s *Store) GetHuntGroupByNumber(number string) (*HuntGroup, error) {
	var g HuntGroup
	var en int
	err := s.db.QueryRow(`SELECT id, name, number, strategy, ring_timeout_seconds, enabled, no_answer, voicemail, voicemail_pin FROM hunt_groups WHERE number=?`, number).
		Scan(&g.ID, &g.Name, &g.Number, &g.Strategy, &g.RingTimeoutSeconds, &en, &g.NoAnswer, &g.Voicemail, &g.VoicemailPIN)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	g.Enabled = en != 0
	return &g, nil
}

func (s *Store) HuntMembers(groupID int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT extension FROM hunt_group_members WHERE group_id=? ORDER BY priority, id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var exts []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		exts = append(exts, e)
	}
	return exts, rows.Err()
}

func (s *Store) CreateHuntGroup(name, number, strategy string, ringTimeout int) error {
	if ringTimeout <= 0 {
		ringTimeout = 20
	}
	_, err := s.db.Exec(`INSERT INTO hunt_groups(name, number, strategy, ring_timeout_seconds) VALUES(?,?,?,?)`,
		name, number, strategy, ringTimeout)
	return err
}

func (s *Store) UpdateHuntGroup(id int64, name, number, strategy string, ringTimeout int) error {
	if ringTimeout <= 0 {
		ringTimeout = 20
	}
	_, err := s.db.Exec(`UPDATE hunt_groups SET name=?, number=?, strategy=?, ring_timeout_seconds=? WHERE id=?`,
		name, number, strategy, ringTimeout, id)
	return err
}

// SetHuntNoAnswer sets the number that gets the group's unanswered calls.
func (s *Store) SetHuntNoAnswer(id int64, number string) error {
	_, err := s.db.Exec(`UPDATE hunt_groups SET no_answer=? WHERE id=?`, number, id)
	return err
}

// SetHuntVoicemail switches the mailbox of a group on or off and sets its PIN.
func (s *Store) SetHuntVoicemail(id int64, on bool, pin string) error {
	_, err := s.db.Exec(`UPDATE hunt_groups SET voicemail=?, voicemail_pin=? WHERE id=?`, on, pin, id)
	return err
}

// GroupMailboxesOf returns the numbers of the groups with voicemail that an extension
// is a member of.
func (s *Store) GroupMailboxesOf(ext string) ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT g.number FROM hunt_groups g JOIN hunt_group_members m ON m.group_id=g.id
		WHERE g.voicemail<>0 AND m.extension=? ORDER BY g.number`, ext)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var numbers []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		numbers = append(numbers, n)
	}
	return numbers, rows.Err()
}

func (s *Store) DeleteHuntGroup(id int64) error {
	_, err := s.db.Exec(`DELETE FROM hunt_group_members WHERE group_id=?`, id)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM hunt_groups WHERE id=?`, id)
	return err
}

func (s *Store) SetHuntMembers(groupID int64, members []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM hunt_group_members WHERE group_id=?`, groupID); err != nil {
		return err
	}
	for i, m := range members {
		if _, err := tx.Exec(`INSERT INTO hunt_group_members(group_id, extension, priority) VALUES(?,?,?)`, groupID, m, i); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) HuntGroupReferenced(number string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM trunk_routes WHERE route_target=?1 AND route_type IN ('group','number')
		OR no_answer=?1 OR closed=?1`, number).Scan(&n)
	return n > 0, err
}

// Conference
func (s *Store) ListConferences() ([]Conference, error) {
	rows, err := s.db.Query(`SELECT id, name, number, pin_hash, max_participants, enabled FROM conferences ORDER BY number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Conference
	for rows.Next() {
		var c Conference
		var en int
		if err := rows.Scan(&c.ID, &c.Name, &c.Number, &c.PINHash, &c.MaxParticipants, &en); err != nil {
			return nil, err
		}
		c.Enabled = en != 0
		list = append(list, c)
	}
	return list, rows.Err()
}

func (s *Store) GetConference(id int64) (*Conference, error) {
	var c Conference
	var en int
	err := s.db.QueryRow(`SELECT id, name, number, pin_hash, max_participants, enabled FROM conferences WHERE id=?`, id).
		Scan(&c.ID, &c.Name, &c.Number, &c.PINHash, &c.MaxParticipants, &en)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.Enabled = en != 0
	return &c, nil
}

func (s *Store) GetConferenceByNumber(number string) (*Conference, error) {
	var c Conference
	var en int
	err := s.db.QueryRow(`SELECT id, name, number, pin_hash, max_participants, enabled FROM conferences WHERE number=?`, number).
		Scan(&c.ID, &c.Name, &c.Number, &c.PINHash, &c.MaxParticipants, &en)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.Enabled = en != 0
	return &c, nil
}

func (s *Store) CreateConference(name, number, pin string, maxParticipants int) error {
	if maxParticipants < 2 {
		maxParticipants = 16
	}
	hash := "" // no PIN: open to everyone
	if pin != "" {
		var err error
		if hash, err = HashPassword(pin); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`INSERT INTO conferences(name, number, pin_hash, max_participants) VALUES(?,?,?,?)`,
		name, number, hash, maxParticipants)
	return err
}

func (s *Store) UpdateConference(id int64, name, number, pin string, maxParticipants int) error {
	if maxParticipants < 2 {
		maxParticipants = 16
	}
	if pin != "" {
		hash, err := HashPassword(pin)
		if err != nil {
			return err
		}
		_, err = s.db.Exec(`UPDATE conferences SET name=?, number=?, pin_hash=?, max_participants=? WHERE id=?`,
			name, number, hash, maxParticipants, id)
		return err
	}
	_, err := s.db.Exec(`UPDATE conferences SET name=?, number=?, max_participants=? WHERE id=?`,
		name, number, maxParticipants, id)
	return err
}

func (s *Store) DeleteConference(id int64) error {
	_, err := s.db.Exec(`DELETE FROM conferences WHERE id=?`, id)
	return err
}

// Paging
func (s *Store) ListPagingGroups() ([]PagingGroup, error) {
	rows, err := s.db.Query(`SELECT id, name, code, mode, multicast_address, channel, codec, phones, enabled FROM paging_groups ORDER BY code`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []PagingGroup
	for rows.Next() {
		var p PagingGroup
		var en int
		if err := rows.Scan(&p.ID, &p.Name, &p.Code, &p.Mode, &p.MulticastAddress, &p.Channel, &p.Codec, &p.Phones, &en); err != nil {
			return nil, err
		}
		p.Enabled = en != 0
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) GetPagingGroup(id int64) (*PagingGroup, error) {
	var p PagingGroup
	var en int
	err := s.db.QueryRow(`SELECT id, name, code, mode, multicast_address, channel, codec, phones, enabled FROM paging_groups WHERE id=?`, id).
		Scan(&p.ID, &p.Name, &p.Code, &p.Mode, &p.MulticastAddress, &p.Channel, &p.Codec, &p.Phones, &en)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Enabled = en != 0
	return &p, nil
}

func (s *Store) GetPagingByCode(code string) (*PagingGroup, error) {
	code = trimStar(code)
	var p PagingGroup
	var en int
	err := s.db.QueryRow(`SELECT id, name, code, mode, multicast_address, channel, codec, phones, enabled FROM paging_groups WHERE code=?`, code).
		Scan(&p.ID, &p.Name, &p.Code, &p.Mode, &p.MulticastAddress, &p.Channel, &p.Codec, &p.Phones, &en)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.Enabled = en != 0
	return &p, nil
}

func trimStar(s string) string {
	for len(s) > 0 && s[0] == '*' {
		s = s[1:]
	}
	return s
}

func (s *Store) PagingMembers(groupID int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT extension FROM paging_group_members WHERE group_id=?`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var exts []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		exts = append(exts, e)
	}
	return exts, rows.Err()
}

func (p PagingGroup) withDefaults() PagingGroup {
	p.Code = trimStar(p.Code)
	if p.Mode == "" {
		p.Mode = "unicast"
	}
	if p.Codec == "" {
		p.Codec = PageCodecPCMU
	}
	return p
}

// CreatePagingGroup adds an enabled group.
func (s *Store) CreatePagingGroup(p PagingGroup) error {
	p = p.withDefaults()
	_, err := s.db.Exec(`INSERT INTO paging_groups(name, code, mode, multicast_address, channel, codec, phones) VALUES(?,?,?,?,?,?,?)`,
		p.Name, p.Code, p.Mode, p.MulticastAddress, p.Channel, p.Codec, p.Phones)
	return err
}

// UpdatePagingGroup changes the group with p.ID; whether it is enabled stays.
func (s *Store) UpdatePagingGroup(p PagingGroup) error {
	p = p.withDefaults()
	_, err := s.db.Exec(`UPDATE paging_groups SET name=?, code=?, mode=?, multicast_address=?, channel=?, codec=?, phones=? WHERE id=?`,
		p.Name, p.Code, p.Mode, p.MulticastAddress, p.Channel, p.Codec, p.Phones, p.ID)
	return err
}

func (s *Store) DeletePagingGroup(id int64) error {
	_, err := s.db.Exec(`DELETE FROM paging_group_members WHERE group_id=?`, id)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM paging_groups WHERE id=?`, id)
	return err
}

func (s *Store) SetPagingMembers(groupID int64, members []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM paging_group_members WHERE group_id=?`, groupID); err != nil {
		return err
	}
	for _, m := range members {
		if _, err := tx.Exec(`INSERT INTO paging_group_members(group_id, extension) VALUES(?,?)`, groupID, m); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Trunk routes (inbound only; connection details in config.toml)
func (s *Store) GetTrunkRoute(trunkID int) (*TrunkRoute, error) {
	var t TrunkRoute
	err := s.db.QueryRow(`SELECT trunk_id, route_type, route_target, no_answer, closed FROM trunk_routes WHERE trunk_id=?`, trunkID).
		Scan(&t.TrunkID, &t.RouteType, &t.RouteTarget, &t.NoAnswer, &t.Closed)
	if err == sql.ErrNoRows {
		return &TrunkRoute{TrunkID: trunkID, RouteType: "all"}, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// HasTrunkRoute reports whether a trunk has a rule of its own; GetTrunkRoute gives
// the default for one that has not.
func (s *Store) HasTrunkRoute(trunkID int) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM trunk_routes WHERE trunk_id=?`, trunkID).Scan(&n)
	return n > 0, err
}

func (s *Store) ListTrunkRoutes() ([]TrunkRoute, error) {
	rows, err := s.db.Query(`SELECT trunk_id, route_type, route_target, no_answer, closed FROM trunk_routes ORDER BY trunk_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []TrunkRoute
	for rows.Next() {
		var t TrunkRoute
		if err := rows.Scan(&t.TrunkID, &t.RouteType, &t.RouteTarget, &t.NoAnswer, &t.Closed); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *Store) SaveTrunkRoute(t TrunkRoute) error {
	if t.RouteType == "" {
		t.RouteType = "all"
	}
	_, err := s.db.Exec(`INSERT INTO trunk_routes(trunk_id, route_type, route_target, no_answer, closed) VALUES(?,?,?,?,?)
		ON CONFLICT(trunk_id) DO UPDATE SET route_type=excluded.route_type, route_target=excluded.route_target,
		no_answer=excluded.no_answer, closed=excluded.closed`,
		t.TrunkID, t.RouteType, t.RouteTarget, t.NoAnswer, t.Closed)
	return err
}

// DeleteTrunkRoute forgets the inbound route of a deleted trunk.
func (s *Store) DeleteTrunkRoute(trunkID int) error {
	_, err := s.db.Exec(`DELETE FROM trunk_routes WHERE trunk_id=?`, trunkID)
	return err
}

func FormatErr(id int, msg string) error {
	return fmt.Errorf("trunk %d: %s", id, msg)
}
