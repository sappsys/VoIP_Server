package store

import (
	"testing"
	"time"

	"github.com/sappsys/VoIP_Server/internal/hours"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestOptionsKeepDefaults(t *testing.T) {
	st, _ := openTemp(t)
	o, err := st.Options()
	must(t, err)
	if !o.AnnounceRecording || o.GuardFailures != 10 || o.AlertAfterMinutes != 2 {
		t.Errorf("defaults: %+v", o)
	}
	must(t, st.UpdateOptions(func(o *Options) { o.AnnounceRecording, o.GuardFailures = false, 0 }))
	must(t, st.UpdateOptions(func(o *Options) { o.BlockWithheld = true }))
	o, err = st.Options()
	must(t, err)
	if o.AnnounceRecording || o.GuardFailures != 0 || !o.BlockWithheld || o.RecordingDays != 90 {
		t.Errorf("stored: %+v", o)
	}
}

func TestTimetableRoundTrip(t *testing.T) {
	st, _ := openTemp(t)
	var week [7]string
	week[time.Monday] = "09:00-17:30"
	must(t, st.SaveOpeningHours(week))
	must(t, st.AddHoliday(hours.Holiday{From: "2026-12-25", Name: "Christmas"}))
	must(t, st.UpdateOptions(func(o *Options) { o.HoursEnabled = true }))
	tt, err := st.Timetable()
	must(t, err)
	if !tt.Enabled || tt.Week != week || len(tt.Holidays) != 1 || tt.Holidays[0].To != "2026-12-25" {
		t.Errorf("%+v", tt)
	}
	week[2] = "9 to 5"
	if st.SaveOpeningHours(week) == nil {
		t.Error("bad times accepted")
	}
	if st.AddHoliday(hours.Holiday{From: "2026-12-25", To: "2026-12-24"}) == nil || st.AddHoliday(hours.Holiday{From: "soon"}) == nil {
		t.Error("bad dates accepted")
	}
	must(t, st.DeleteHoliday(tt.Holidays[0].ID))
	if tt, _ = st.Timetable(); len(tt.Holidays) != 0 {
		t.Error("holiday not deleted")
	}
}

func TestSearchCalls(t *testing.T) {
	st, _ := openTemp(t)
	day := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for i, e := range []CallLogEntry{
		{Caller: "02079460000", Callee: "101", CallerName: "Smith & Co", Direction: "inbound-trunk"},
		{Caller: "101", Callee: "90100%", Direction: "outbound-trunk"},
		{Caller: "101", Callee: "102"},
	} {
		e.StartedAt = day.Add(time.Duration(i) * 24 * time.Hour)
		id, err := st.LogCall(e)
		must(t, err)
		if i == 0 {
			must(t, st.FinishCall(id, ResultAnswered, 42))
		}
	}
	for _, tc := range []struct {
		name string
		f    CallFilter
		want int
	}{
		{"all", CallFilter{}, 3},
		{"name", CallFilter{Text: "smith"}, 1},
		{"number", CallFilter{Text: "101"}, 3},
		{"percent is not a wildcard", CallFilter{Text: "0%"}, 1},
		{"underscore is not a wildcard", CallFilter{Text: "_"}, 0},
		{"direction", CallFilter{Direction: "internal"}, 1},
		{"result", CallFilter{Result: ResultAnswered}, 1},
		{"days", CallFilter{From: day.Add(time.Hour), To: day.Add(25 * time.Hour)}, 1},
	} {
		n, err := st.CountCalls(tc.f)
		must(t, err)
		list, err := st.SearchCalls(tc.f, -1, 0)
		must(t, err)
		if n != tc.want || len(list) != tc.want {
			t.Errorf("%s: count %d, list %d, want %d", tc.name, n, len(list), tc.want)
		}
	}
	page, _ := st.SearchCalls(CallFilter{}, 2, 2)
	if len(page) != 1 || page[0].Seconds != 42 || page[0].Result != ResultAnswered {
		t.Errorf("second page %+v", page)
	}
}

func TestVoicemailAndRecordings(t *testing.T) {
	st, _ := openTemp(t)
	must(t, st.AddVoicemail(VoicemailMessage{Mailbox: "101", Caller: "0207", CreatedAt: time.Now(), Seconds: 5, File: "a.wav"}))
	must(t, st.AddVoicemail(VoicemailMessage{Mailbox: "101", Caller: "102", CreatedAt: time.Now(), Seconds: 6, File: "b.wav"}))
	must(t, st.AddVoicemail(VoicemailMessage{Mailbox: "102", Caller: "101", CreatedAt: time.Now(), Seconds: 6, File: "c.wav"}))
	list, err := st.ListVoicemail("101")
	must(t, err)
	if len(list) != 2 || list[0].File != "a.wav" || list[0].Heard {
		t.Fatalf("%+v", list)
	}
	must(t, st.SetVoicemailHeard(list[0].ID, true))
	if fresh, heard, err := st.CountVoicemail("101"); err != nil || fresh != 1 || heard != 1 {
		t.Errorf("new %d, heard %d, %v", fresh, heard, err)
	}
	must(t, st.DeleteVoicemail(list[0].ID))
	if m, err := st.GetVoicemail(list[0].ID); m != nil || err != nil {
		t.Errorf("deleted message: %v, %v", m, err)
	}

	old := time.Now().Add(-48 * time.Hour)
	must(t, st.AddRecording(Recording{Caller: "101", Callee: "102", StartedAt: old, File: "old.wav"}))
	must(t, st.AddRecording(Recording{Caller: "101", Callee: "102", StartedAt: time.Now(), File: "new.wav"}))
	due, err := st.RecordingsBefore(time.Now().Add(-24 * time.Hour))
	must(t, err)
	if len(due) != 1 || due[0].File != "old.wav" {
		t.Errorf("due %+v", due)
	}
}

func TestAttendants(t *testing.T) {
	st, _ := openTemp(t)
	a := Attendant{Name: "Main", Number: "700", Enabled: true, Keys: map[string]string{"1": "101", "*": "500", "x": "102", "2": ""}}
	must(t, st.SaveAttendant(a))
	if st.SaveAttendant(a) == nil {
		t.Error("the same number twice")
	}
	got, err := st.GetAttendantByNumber("700")
	must(t, err)
	if got == nil || len(got.Keys) != 2 || got.Keys["*"] != "500" || got.TimeoutSeconds != 5 {
		t.Fatalf("%+v", got)
	}
	got.Keys, got.DirectDial = map[string]string{"3": "102"}, true
	must(t, st.SaveAttendant(*got))
	list, err := st.ListAttendants()
	must(t, err)
	if len(list) != 1 || len(list[0].Keys) != 1 || !list[0].DirectDial {
		t.Errorf("%+v", list)
	}
	must(t, st.DeleteAttendant(got.ID))
	if got, _ := st.GetAttendantByNumber("700"); got != nil {
		t.Error("not deleted")
	}
}

func TestBlockedCallersAndRoutes(t *testing.T) {
	st, _ := openTemp(t)
	must(t, st.BlockCaller("02079460000", "sales"))
	must(t, st.BlockCaller("02079460000", "again"))
	list, err := st.ListBlockedCallers()
	must(t, err)
	if len(list) != 1 || list[0].Note != "sales" {
		t.Fatalf("%+v", list)
	}
	must(t, st.UnblockCaller(list[0].ID))

	must(t, st.CreateHuntGroup("Sales", "500", "simultaneous", 20))
	g, _ := st.GetHuntGroupByNumber("500")
	must(t, st.SetHuntNoAnswer(g.ID, "*71101"))
	if g, _ = st.GetHuntGroup(g.ID); g.NoAnswer != "*71101" {
		t.Errorf("%+v", g)
	}
	must(t, st.SaveTrunkRoute(TrunkRoute{TrunkID: 1, RouteType: "all", Closed: "500", NoAnswer: "*71101"}))
	r, err := st.GetTrunkRoute(1)
	must(t, err)
	if r.Closed != "500" || r.NoAnswer != "*71101" {
		t.Errorf("%+v", r)
	}
	if used, _ := st.HuntGroupReferenced("500"); !used {
		t.Error("a group used outside opening hours counts as unused")
	}
}
