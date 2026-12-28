package web

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/recording"
	"github.com/sappsys/VoIP_Server/internal/store"
)

func saveExt(t *testing.T, s *Server, e config.Extension) {
	t.Helper()
	e.Enabled, e.Password = true, "secret"
	if err := config.SaveExtension(s.extDir, &e); err != nil {
		t.Fatal(err)
	}
}

func getStatus(t *testing.T, s *Server, c *http.Cookie, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(c)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	return rr.Code, rr.Body.String()
}

func writeTestWAV(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := recording.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w.Add(0, make([]int16, 1600))
	if _, err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtensionServicesAreSavedAndKept(t *testing.T) {
	s, _, _ := testWebServer(t)
	c := loginAs(t, s, "admin")
	form := url.Values{"extension": {"101"}, "password": {"pw"}, "enabled": {"1"}, "voicemail": {"1"}, "voicemail_pin": {"2468"},
		"forward_busy": {"102"}, "ring_seconds": {"25"}, "outside_calls": {"except"}, "outside_numbers": {"09, 118"}, "record_calls": {"outside"}}
	if rr := post(t, s, c, "/extensions/save", form); rr.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	exts, _ := s.loadExtensions()
	e := *exts["101"]
	if !e.Voicemail || e.VoicemailPIN != "2468" || e.ForwardBusy != "102" || e.RingSeconds != 25 || e.OutsideCalls != "except" || len(e.OutsideNumbers) != 2 || e.RecordCalls != "outside" {
		t.Fatalf("saved %+v", e)
	}
	// The older fields alone, and the full form without the PIN, lose nothing.
	for _, f := range []url.Values{{"extension": {"101"}, "display_name": {"Bob"}, "enabled": {"1"}}, form} {
		f.Del("voicemail_pin")
		f.Del("password")
		if rr := post(t, s, c, "/extensions/save", f); rr.Code != http.StatusSeeOther {
			t.Fatalf("%d %s", rr.Code, rr.Body)
		}
		exts, _ = s.loadExtensions()
		if n := exts["101"]; n.VoicemailPIN != "2468" || n.ForwardBusy != "102" || n.Password != "pw" || n.OutsideCalls != "except" {
			t.Fatalf("after %v: %+v", f, n)
		}
	}
	if _, page := getStatus(t, s, c, "/extensions?edit=101"); strings.Contains(page, "2468") {
		t.Fatal("the PIN is shown on the page")
	}
	for _, bad := range []url.Values{{"voicemail_pin": {"12"}}, {"outside_calls": {"only"}, "outside_numbers": {""}}, {"ring_seconds": {"2"}}, {"record_calls": {"x"}}} {
		f := url.Values{"extension": {"101"}, "outside_calls": {""}}
		for k, v := range bad {
			f[k] = v
		}
		if rr := post(t, s, c, "/extensions/save", f); rr.Code != http.StatusBadRequest {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestCallsSearchExportAndBlock(t *testing.T) {
	s, st, _ := testWebServer(t)
	for _, e := range []store.CallLogEntry{
		{Caller: "07700900123", CallerName: `=HYPERLINK("x")`, Callee: "110", Direction: "inbound-trunk", TrunkName: "A", Result: store.ResultAnswered, Seconds: 61},
		{Caller: "110", Callee: "111", Direction: "internal", Result: store.ResultUnanswered},
		{Caller: "+441632960000", Callee: "110", Direction: "inbound-trunk", TrunkName: "A"},
	} {
		if _, err := st.LogCall(e); err != nil {
			t.Fatal(err)
		}
	}
	c := loginAs(t, s, "admin")
	_, page := getStatus(t, s, c, "/calls?q=0123")
	if !strings.Contains(page, "07700900123") || strings.Contains(page, "<td>111</td>") || !strings.Contains(page, "1:01") || !strings.Contains(page, "/security/block") {
		t.Fatalf("search page:\n%s", page)
	}
	today := time.Now().Format(time.DateOnly)
	if _, page = getStatus(t, s, c, "/calls?from="+today+"&to="+today); !strings.Contains(page, "3 calls") {
		t.Fatal("today's calls are not all found")
	}
	_, body := getStatus(t, s, c, "/calls/export.csv?direction=inbound-trunk")
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\ufeff"))).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("csv: %v %q", err, body)
	}
	if rows[1][2] != "+441632960000" || rows[2][3] != `'=HYPERLINK("x")` || rows[2][7] != "61" {
		t.Fatalf("csv rows %q", rows)
	}

	rr := post(t, s, c, "/security/block", url.Values{"number": {"07700900123"}, "back": {"/calls?q=0123"}})
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/calls?q=0123" {
		t.Fatalf("block: %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if _, page = getStatus(t, s, c, "/calls?q=0123"); strings.Contains(page, `action="/security/block"`) {
		t.Fatal("a blocked caller still has a block button")
	}
	if rr := post(t, s, c, "/security/block", url.Values{"number": {"0123"}, "back": {"//evil.example"}}); rr.Header().Get("Location") != "/security" {
		t.Fatalf("redirected to %q", rr.Header().Get("Location"))
	}
	for _, bad := range []string{"", "*", "0*", "anonymous"} {
		if rr := post(t, s, c, "/security/block", url.Values{"number": {bad}}); rr.Code != http.StatusBadRequest {
			t.Errorf("block %q accepted", bad)
		}
	}
	v := loginAs(t, s, "viewer")
	if _, page = getStatus(t, s, v, "/calls"); strings.Contains(page, "/security/block") {
		t.Fatal("block button shown to a view-only user")
	}
}

// A user without administrator rights reaches the own mailbox only.
func TestVoicemailAccess(t *testing.T) {
	s, st, _ := testWebServer(t)
	saveExt(t, s, config.Extension{Extension: "101", Voicemail: true})
	saveExt(t, s, config.Extension{Extension: "102", Voicemail: true})
	for _, box := range []string{"101", "102"} {
		writeTestWAV(t, s.audio().Message(box, "m.wav"))
		if err := st.AddVoicemail(store.VoicemailMessage{Mailbox: box, Caller: "555" + box, CreatedAt: time.Now(), Seconds: 3, File: "m.wav"}); err != nil {
			t.Fatal(err)
		}
	}
	c := loginAs(t, s, "viewer")
	if _, page := getStatus(t, s, c, "/voicemail?box=102"); strings.Contains(page, "555") {
		t.Fatal("a user without an extension sees messages")
	}
	if err := st.SetWebUserExtension("viewer", "101"); err != nil {
		t.Fatal(err)
	}
	_, page := getStatus(t, s, c, "/voicemail?box=102")
	if !strings.Contains(page, "555101") || strings.Contains(page, "555102") {
		t.Fatal("wrong mailbox shown")
	}
	if code, _ := getStatus(t, s, c, "/voicemail/file?id=1"); code != http.StatusOK {
		t.Fatalf("own message: %d", code)
	}
	if code, _ := getStatus(t, s, c, "/voicemail/file?id=2"); code != http.StatusNotFound {
		t.Fatalf("message of 102: %d", code)
	}
	for _, path := range []string{"/voicemail/delete", "/voicemail/heard"} {
		if rr := post(t, s, c, path, url.Values{"id": {"2"}}); rr.Code != http.StatusNotFound {
			t.Fatalf("%s on another mailbox: %d", path, rr.Code)
		}
	}
	if rr := post(t, s, c, "/voicemail/greeting/delete", url.Values{"box": {"102"}}); rr.Code != http.StatusNotFound {
		t.Fatalf("greeting of 102: %d", rr.Code)
	}
	for _, path := range []string{"/security", "/calls/recordings", "/calls/recordings/file?id=1", "/menus/greeting/file?number=700"} {
		if code, _ := getStatus(t, s, c, path); code != http.StatusForbidden {
			t.Errorf("%s for a view-only user: %d", path, code)
		}
	}
	for _, path := range []string{"/menus/save", "/hours/save", "/hours/holiday", "/security/withheld", "/security/login", "/security/login/unblock", "/security/unblock",
		"/settings/recording", "/settings/alerts", "/settings/alerts/test", "/calls/recordings/delete"} {
		if rr := post(t, s, c, path, url.Values{}); rr.Code != http.StatusForbidden {
			t.Errorf("POST %s for a view-only user: %d", path, rr.Code)
		}
	}
	if a := loginAs(t, s, "admin"); true {
		if _, page := getStatus(t, s, a, "/voicemail?box=102"); !strings.Contains(page, "555102") {
			t.Fatal("administrator does not see the mailbox")
		}
	}
}

func TestGreetingUpload(t *testing.T) {
	s, _, _ := testWebServer(t)
	saveExt(t, s, config.Extension{Extension: "101", Voicemail: true})
	c := loginAs(t, s, "admin")
	upload := func(data []byte) int {
		var b bytes.Buffer
		m := multipart.NewWriter(&b)
		_ = m.WriteField("box", "101")
		f, _ := m.CreateFormFile("file", "x.wav")
		_, _ = f.Write(data)
		_ = m.Close()
		req := httptest.NewRequest(http.MethodPost, "/voicemail/greeting/upload", &b)
		req.Header.Set("Content-Type", m.FormDataContentType())
		req.AddCookie(c)
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		return rr.Code
	}
	if code := upload([]byte("this is not audio")); code != http.StatusBadRequest || isFile(s.audio().Greeting("101")) {
		t.Fatalf("bad file: %d", code)
	}
	src := filepath.Join(t.TempDir(), "g.wav")
	writeTestWAV(t, src)
	data, _ := os.ReadFile(src)
	if code := upload(data); code != http.StatusSeeOther || !isFile(s.audio().Greeting("101")) {
		t.Fatalf("good file: %d", code)
	}
	if code, body := getStatus(t, s, c, "/voicemail/greeting/file?box=101"); code != http.StatusOK || body != string(data) {
		t.Fatalf("playback: %d", code)
	}
	if rr := post(t, s, c, "/voicemail/greeting/delete", url.Values{"box": {"101"}}); rr.Code != http.StatusSeeOther || isFile(s.audio().Greeting("101")) {
		t.Fatalf("delete: %d", rr.Code)
	}
}

func TestMenusHoursSecurityAndRoutes(t *testing.T) {
	s, st, _ := testWebServer(t)
	c := loginAs(t, s, "admin")
	ok := func(path string, f url.Values) *httptest.ResponseRecorder {
		t.Helper()
		rr := post(t, s, c, path, f)
		if rr.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", path, rr.Code, rr.Body)
		}
		return rr
	}
	bad := func(path string, f url.Values) {
		t.Helper()
		if rr := post(t, s, c, path, f); rr.Code != http.StatusBadRequest {
			t.Fatalf("%s %v: %d, want 400", path, f, rr.Code)
		}
	}
	rr := ok("/menus/save", url.Values{"number": {"700"}, "name": {"Main"}, "enabled": {"1"}, "timeout_seconds": {"7"}, "key0": {"101"}, "key10": {"500"}, "timeout_target": {"102"}})
	if rr.Header().Get("Location") != "/menus?edit=1" {
		t.Fatalf("after adding: %q", rr.Header().Get("Location"))
	}
	m, _ := st.GetAttendantByNumber("700")
	if m == nil || m.Keys["1"] != "101" || m.Keys["*"] != "500" || m.TimeoutSeconds != 7 || m.TimeoutTarget != "102" {
		t.Fatalf("menu %+v", m)
	}
	bad("/menus/save", url.Values{"number": {"800"}})
	bad("/menus/save", url.Values{"number": {"700"}}) // exists

	ok("/trunks/save", trunkFormValues("Provider", "90"))
	ok("/trunks/route", url.Values{"trunk_id": {"1"}, "route_type": {"number"}, "route_target": {"700"}, "closed": {"*71101"}, "no_answer": {"102"}})
	if rt, _ := st.GetTrunkRoute(1); rt.RouteTarget != "700" || rt.Closed != "*71101" || rt.NoAnswer != "102" {
		t.Fatalf("route %+v", rt)
	}
	bad("/menus/delete", url.Values{"id": {"1"}}) // the route uses it
	ok("/trunks/route", url.Values{"trunk_id": {"1"}, "route_type": {"all"}})
	ok("/menus/delete", url.Values{"id": {"1"}})

	ok("/hunt/save", url.Values{"number": {"500"}, "name": {"G"}, "strategy": {"simultaneous"}, "members": {"101"}, "no_answer": {"102"}})
	if g, _ := st.GetHuntGroupByNumber("500"); g.NoAnswer != "102" {
		t.Fatalf("group %+v", g)
	}
	bad("/hunt/save", url.Values{"id": {"1"}, "number": {"500"}, "no_answer": {"500"}})

	ok("/hours/save", url.Values{"enabled": {"1"}, "mode": {"closed"}, "day1": {"09:00-17:30"}})
	bad("/hours/save", url.Values{"day1": {"nine to five"}})
	ok("/hours/holiday", url.Values{"from": {"2026-12-25"}, "to": {"2026-12-26"}, "name": {"Christmas"}})
	bad("/hours/holiday", url.Values{"from": {"2026-12-25"}, "to": {"2026-12-24"}})
	tt, _ := st.Timetable()
	if open, _ := tt.OpenAt(time.Now()); open || tt.Week[time.Monday] != "09:00-17:30" || len(tt.Holidays) != 1 {
		t.Fatalf("timetable %+v", tt)
	}
	ok("/security/login", url.Values{"failures": {"5"}, "minutes": {"3"}, "block_minutes": {"30"}, "never": {"192.168.1.0/24"}})
	bad("/security/login", url.Values{"failures": {"5"}, "minutes": {"3"}, "block_minutes": {"30"}, "never": {"home"}})
	ok("/security/withheld", url.Values{"withheld": {"1"}})
	ok("/settings/recording", url.Values{"days": {"30"}})
	bad("/settings/alerts", url.Values{"after": {"1"}, "webhook": {"ftp://x"}})
	bad("/settings/alerts", url.Values{"after": {"1"}, "extensions": {"999"}})
	ok("/settings/alerts", url.Values{"after": {"1"}, "webhook": {"http://ha.local/hook"}})
	o, _ := st.Options()
	if o.GuardFailures != 5 || !o.BlockWithheld || o.AnnounceRecording || o.RecordingDays != 30 || o.AlertWebhook != "http://ha.local/hook" || !o.HoursEnabled {
		t.Fatalf("options %+v", o)
	}
	for _, path := range []string{"/calls", "/calls/recordings", "/voicemail", "/menus", "/hours", "/security", "/settings", "/trunks", "/hunt?edit=1", "/users?edit=1"} {
		if code, page := getStatus(t, s, c, path); code != http.StatusOK || strings.Contains(page, "%!") || strings.Contains(page, "{{") {
			t.Errorf("%s: %d or bad formatting", path, code)
		}
	}
}

// The mailbox of a hunt group is open to its members and administrators.
func TestGroupVoicemail(t *testing.T) {
	s, st, _ := testWebServer(t)
	s.config().Features.VoicemailLeave = "*71"
	for _, n := range []string{"101", "102", "103"} {
		saveExt(t, s, config.Extension{Extension: n})
	}
	admin := loginAs(t, s, "admin")
	form := url.Values{"number": {"500"}, "name": {"Sales"}, "strategy": {"simultaneous"}, "ring_timeout": {"20"}, "members": {"101,102"},
		"voicemail": {"1"}, "voicemail_pin": {"2468"}}
	if rr := post(t, s, admin, "/hunt/save", form); rr.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	g, _ := st.GetHuntGroupByNumber("500")
	if g == nil || !g.Voicemail || g.VoicemailPIN != "2468" {
		t.Fatalf("group = %+v", g)
	}
	if _, page := getStatus(t, s, admin, "/hunt?edit=1"); strings.Contains(page, "2468") || !strings.Contains(page, `value="*71500">500 – group Sales`) {
		t.Fatal("the form shows the PIN, or does not offer the mailbox as a destination")
	}
	form.Set("id", "1")
	form.Set("number", "510") // the number names the mailbox and stays
	form.Set("voicemail_pin", "")
	if rr := post(t, s, admin, "/hunt/save", form); rr.Code != http.StatusSeeOther {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if g, _ = st.GetHuntGroup(1); g.Number != "500" || g.VoicemailPIN != "2468" {
		t.Fatalf("after edit: %+v", g)
	}
	form.Set("voicemail_pin", "12")
	if rr := post(t, s, admin, "/hunt/save", form); rr.Code == http.StatusSeeOther {
		t.Fatal("a PIN of two digits was accepted")
	}

	writeTestWAV(t, s.audio().Message("500", "m.wav"))
	if err := st.AddVoicemail(store.VoicemailMessage{Mailbox: "500", Caller: "555500", CreatedAt: time.Now(), Seconds: 3, File: "m.wav"}); err != nil {
		t.Fatal(err)
	}
	if _, page := getStatus(t, s, admin, "/voicemail?box=500"); !strings.Contains(page, "555500") || !strings.Contains(page, "Sales") {
		t.Fatal("administrator does not see the group's message")
	}
	v := loginAs(t, s, "viewer")
	for ext, want := range map[string]int{"102": http.StatusOK, "103": http.StatusNotFound, "": http.StatusNotFound} {
		if err := st.SetWebUserExtension("viewer", ext); err != nil {
			t.Fatal(err)
		}
		if code, _ := getStatus(t, s, v, "/voicemail/file?id=1"); code != want {
			t.Errorf("user of %q: %d, want %d", ext, code, want)
		}
		if _, page := getStatus(t, s, v, "/voicemail?box=500"); strings.Contains(page, "555500") != (want == http.StatusOK) {
			t.Errorf("user of %q: wrong page", ext)
		}
	}
}

// Every dropdown for a number starts with its default, and choosing that brings the
// default back.
func TestDefaultsCanBeChosenAgain(t *testing.T) {
	s, st, _ := testWebServer(t)
	s.config().Features.VoicemailLeave = "*71"
	c := loginAs(t, s, "admin")
	save := func(path string, f url.Values) {
		t.Helper()
		if rr := post(t, s, c, path, f); rr.Code != http.StatusSeeOther {
			t.Fatalf("%s %v: %d %s", path, f, rr.Code, rr.Body)
		}
	}
	// shown returns the chosen option of a dropdown and checks that the default is first.
	shown := func(path, name, def string) string {
		t.Helper()
		_, page := getStatus(t, s, c, path)
		if strings.Contains(page, "datalist") {
			t.Errorf("%s still has a list that hides its choices", path)
		}
		_, list, ok := strings.Cut(page, `<select name="`+name+`"`)
		list, _, _ = strings.Cut(list, "</select>")
		if !ok || !strings.Contains(list, `<option value=""`) || strings.Index(list, ">"+def+"<") != strings.Index(list, "<option")+strings.Index(list[strings.Index(list, "<option"):], ">") {
			t.Fatalf("%s: %s does not start with %q: %s", path, name, def, list)
		}
		selected := func(list string) (string, bool) {
			for _, o := range strings.Split(list, "<option ")[1:] {
				if strings.Contains(o, " selected>") {
					v, _, _ := strings.Cut(strings.TrimPrefix(o, `value="`), `"`)
					return v, true
				}
			}
			return "", false
		}
		v, found := selected(list)
		if !found {
			t.Fatalf("%s: nothing is chosen in %s", path, name)
		}
		if !slices.ContainsFunc(destKinds, func(k destKind) bool { return k.key == v }) || name == "extension" {
			return v
		}
		// A kind: the number is chosen in the dropdown of that kind.
		_, items, ok := strings.Cut(page, `<select name="`+name+`_`+v+`"`)
		items, _, _ = strings.Cut(items, "</select>")
		n, found := selected(items)
		if !ok || !found {
			t.Fatalf("%s: %s is %q, but none of that kind is chosen", path, name, v)
		}
		return n
	}
	saveExt(t, s, config.Extension{Extension: "101", Voicemail: true})
	saveExt(t, s, config.Extension{Extension: "102"})
	save("/trunks/save", trunkFormValues("Provider", "90"))

	hunt := url.Values{"number": {"500"}, "name": {"G"}, "strategy": {"simultaneous"}, "members": {"101"}}
	save("/hunt/save", hunt)
	hunt.Set("id", "1")
	menu := url.Values{"number": {"700"}, "name": {"M"}, "timeout_seconds": {"5"}}
	save("/menus/save", menu)
	menu.Set("id", "1")
	ext := url.Values{"extension": {"102"}, "enabled": {"1"}, "outside_calls": {""}}
	route := url.Values{"trunk_id": {"1"}}
	user := url.Values{"username": {"viewer"}, "role": {"user"}}
	loginAs(t, s, "viewer")
	u, _ := st.GetWebUserByUsername("viewer")
	user.Set("id", fmt.Sprint(u.ID))

	for _, tc := range []struct {
		page, save, name, def string
		form                  url.Values
		value                 string
	}{
		{"/trunks?rule=1", "/trunks/route", "route_target", "All extensions", route, "500"},
		{"/trunks?rule=1", "/trunks/route", "no_answer", "Busy tone", route, "*71101"},
		{"/trunks?rule=1", "/trunks/route", "closed", "Same as when open", route, "700"},
		{"/trunks?rule=1", "/trunks/route", "closed", "Same as when open", route, "no-answer"},
		{"/hunt?edit=1", "/hunt/save", "no_answer", "Voicemail if switched on, otherwise busy tone", hunt, "102"},
		{"/menus?edit=1", "/menus/save", "key0", "Not used", menu, "101"},
		{"/menus?edit=1", "/menus/save", "timeout_target", "Nobody: ask three times, then hang up", menu, "500"},
		{"/extensions?edit=102", "/extensions/save", "forward_always", "Off", ext, "101"},
		{"/extensions?edit=102", "/extensions/save", "forward_busy", "Off", ext, "101"},
		{"/extensions?edit=102", "/extensions/save", "forward_no_answer", "Off", ext, "101"},
		{"/extensions?edit=102", "/extensions/save", "forward_offline", "Off", ext, "101"},
		{"/users?edit=" + fmt.Sprint(u.ID), "/users/save", "extension", "None", user, "101"},
	} {
		if got := shown(tc.page, tc.name, tc.def); got != "" {
			t.Errorf("%s %s: %q chosen at first", tc.page, tc.name, got)
		}
		values := []string{tc.value, ""}
		if tc.name != "extension" {
			values = []string{tc.value, "9001632960123", ""}
		}
		for _, v := range values {
			want := v
			if tc.form.Set(tc.name, v); len(v) > 10 { // not in the list
				want = otherNumber
				tc.form.Set(tc.name, otherNumber)
				tc.form.Set(tc.name+"_other", v)
			}
			save(tc.save, tc.form)
			if got := shown(tc.page, tc.name, tc.def); got != want {
				t.Errorf("%s %s: %q chosen after saving %q", tc.page, tc.name, got, v)
			}
			if _, page := getStatus(t, s, c, tc.page); want == otherNumber && !strings.Contains(page, `value="`+v+`"`) {
				t.Errorf("%s %s: the other number is not shown", tc.page, tc.name)
			}
		}
	}
	if rt, _ := st.GetTrunkRoute(1); rt.RouteType != "all" || rt.RouteTarget != "" || rt.NoAnswer != "" || rt.Closed != "" {
		t.Errorf("route after going back to the defaults: %+v", rt)
	}
	route.Set("no_answer", otherNumber)
	route.Set("no_answer_other", " ")
	if rr := post(t, s, c, "/trunks/route", route); rr.Code != http.StatusBadRequest {
		t.Errorf("an empty other number was accepted: %d", rr.Code)
	}
}
