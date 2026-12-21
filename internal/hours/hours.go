// Package hours works out whether the business is open.
package hours

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Modes: follow the timetable, or ignore it until changed back.
const (
	Auto   = "auto"
	Open   = "open"
	Closed = "closed"
)

// Holiday is a range of days on which the business is closed.
type Holiday struct {
	ID       int64
	From, To string // 2006-01-02, both included
	Name     string
}

// Timetable says when the business is open. The zero value is always open.
type Timetable struct {
	Enabled  bool
	Mode     string    // Auto unless Open or Closed
	Week     [7]string // by time.Weekday: "09:00-12:30, 13:30-17:30", empty = closed
	Holidays []Holiday
}

type span struct{ from, to int } // minutes from midnight; to may pass 24:00

// ParseDay checks and reads the opening times of one day.
func ParseDay(s string) ([]span, error) {
	var out []span
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		a, b, ok := strings.Cut(strings.ReplaceAll(part, "–", "-"), "-")
		from, err1 := minutes(a)
		to, err2 := minutes(b)
		if !ok || err1 != nil || err2 != nil || from == to || from == 24*60 {
			return nil, fmt.Errorf("%q is not a time range like 09:00-17:30", part)
		}
		if to < from { // past midnight
			to += 24 * 60
		}
		out = append(out, span{from, to})
	}
	return out, nil
}

func minutes(s string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	hour, err1 := strconv.Atoi(h)
	minute, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || len(m) != 2 || hour < 0 || minute < 0 || minute > 59 || hour*60+minute > 24*60 {
		return 0, fmt.Errorf("%q is not a time", s)
	}
	return hour*60 + minute, nil
}

// OpenAt reports whether the business is open at t, and why.
func (tt Timetable) OpenAt(t time.Time) (open bool, reason string) {
	switch {
	case !tt.Enabled:
		return true, "opening hours are not used"
	case tt.Mode == Open:
		return true, "set to open"
	case tt.Mode == Closed:
		return false, "set to closed"
	}
	now := t.Hour()*60 + t.Minute()
	if name, ok := tt.holiday(t); ok {
		return false, "holiday: " + name
	}
	if within(tt.Week[t.Weekday()], now) {
		return true, "within opening hours"
	}
	// Still open since yesterday evening, unless yesterday was a holiday.
	yesterday := time.Date(t.Year(), t.Month(), t.Day()-1, 12, 0, 0, 0, t.Location())
	if _, ok := tt.holiday(yesterday); !ok && within(tt.Week[yesterday.Weekday()], now+24*60) {
		return true, "within opening hours"
	}
	return false, "outside opening hours"
}

func (tt Timetable) holiday(t time.Time) (string, bool) {
	day := t.Format(time.DateOnly)
	for _, h := range tt.Holidays {
		if h.From <= day && day <= h.To {
			if h.Name == "" {
				return h.From, true
			}
			return h.Name, true
		}
	}
	return "", false
}

func within(day string, minute int) bool {
	spans, _ := ParseDay(day)
	for _, s := range spans {
		if s.from <= minute && minute < s.to {
			return true
		}
	}
	return false
}
