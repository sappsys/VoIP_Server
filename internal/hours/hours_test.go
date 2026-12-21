package hours

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.UTC)
	if err != nil {
		panic(err)
	}
	return t
}

func TestOpenAt(t *testing.T) {
	tt := Timetable{Enabled: true, Holidays: []Holiday{{From: "2026-12-25", To: "2026-12-28", Name: "Christmas"}}}
	for d := time.Monday; d <= time.Thursday; d++ {
		tt.Week[d] = "09:00-12:30, 13:30-17:30"
	}
	tt.Week[time.Friday] = "20:00-02:00"

	for _, tc := range []struct {
		when string
		want bool
	}{
		{"2026-12-21 08:59", false}, // Monday
		{"2026-12-21 09:00", true},
		{"2026-12-21 12:30", false},
		{"2026-12-21 13:30", true},
		{"2026-12-21 17:30", false},
		{"2026-12-20 10:00", false}, // Sunday
		{"2026-12-18 23:59", true},  // Friday night
		{"2026-12-19 01:59", true},
		{"2026-12-19 02:00", false},
		{"2026-12-25 20:30", false}, // holiday Friday
		{"2026-12-26 01:00", false}, // and the night after it
		{"2026-12-28 10:00", false}, // holiday Monday
		{"2026-12-29 10:00", true},
	} {
		if got, why := tt.OpenAt(at(tc.when)); got != tc.want {
			t.Errorf("%s: open = %v (%s)", tc.when, got, why)
		}
	}

	tt.Mode = Closed
	if open, _ := tt.OpenAt(at("2026-12-21 10:00")); open {
		t.Error("closed by hand, but open")
	}
	tt.Mode = Open
	if open, _ := tt.OpenAt(at("2026-12-25 10:00")); !open {
		t.Error("opened by hand, but closed")
	}
	if open, _ := (Timetable{}).OpenAt(at("2026-12-20 03:00")); !open {
		t.Error("closed although opening hours are not used")
	}
}

func TestParseDay(t *testing.T) {
	for _, bad := range []string{"9-5", "09:00", "25:00-26:00", "09:00-09:00", "09:5-10:00", "24:00-01:00", "x"} {
		if _, err := ParseDay(bad); err == nil {
			t.Errorf("ParseDay(%q) accepted", bad)
		}
	}
	for _, good := range []string{"", "00:00-24:00", "9:00 - 17:30", "22:00-06:00"} {
		if _, err := ParseDay(good); err != nil {
			t.Errorf("ParseDay(%q): %v", good, err)
		}
	}
}
