package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/pbx"
	"github.com/sappsys/VoIP_Server/internal/registrar"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/trunk"
)

func get(t *testing.T, s *Server, cookie *http.Cookie, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, rr.Code)
	}
	return rr.Body.String()
}

func trunkFormValues(name, prefix string) url.Values {
	return url.Values{"name": {name}, "prefix": {prefix}, "server": {"sip.example.net:5060"},
		"transport": {"udp"}, "username": {"acct"}, "password": {"pw-1"}, "register": {"1"}, "keepalive": {"options"},
		"keepalive_seconds": {""}, "register_expiry_seconds": {"600"}, "inbound_hosts": {"198.51.100.0/24, 203.0.113.7"},
		"enabled": {"1"}}
}

func TestTrunkAddEditDeleteInWebUI(t *testing.T) {
	s, st, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	dir := filepath.Join(filepath.Dir(s.cfgPath), "trunks")

	if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("Provider", "90")); rr.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rr.Code, rr.Body)
	}
	file := filepath.Join(dir, "trunk-1.toml")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatalf("trunk file: %v", err)
	}
	if info.Mode().Perm()&0o007 != 0 {
		t.Errorf("trunk file holds a password but is world-accessible: %v", info.Mode())
	}
	tr, ok := s.config().TrunkByIDAny(1)
	if !ok || tr.Name != "Provider" || tr.Password != "pw-1" || tr.RegisterExpirySeconds != 600 ||
		len(tr.InboundHosts) != 2 || !tr.Editable() || !tr.Registers() || !tr.Pings() {
		t.Fatalf("loaded trunk = %+v", tr)
	}
	if tr.KeepaliveSeconds <= 0 {
		t.Errorf("blank ping interval should take the default, got %d", tr.KeepaliveSeconds)
	}
	if page := get(t, s, cookie, "/trunks"); !strings.Contains(page, "Provider") || strings.Contains(page, "pw-1") {
		t.Error("trunks page must list the trunk and never show its password")
	}

	// Edit with a blank password keeps it.
	form := trunkFormValues("Provider B", "90")
	form.Set("id", "1")
	form.Set("password", "")
	if rr := post(t, s, cookie, "/trunks/save", form); rr.Code != http.StatusSeeOther {
		t.Fatalf("edit: %d %s", rr.Code, rr.Body)
	}
	if tr, _ := s.config().TrunkByIDAny(1); tr.Name != "Provider B" || tr.Password != "pw-1" {
		t.Fatalf("after edit = %+v", tr)
	}

	// A second trunk gets the next ID; a clashing prefix is refused.
	if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("Other", "90")); rr.Code == http.StatusSeeOther {
		t.Error("duplicate prefix accepted")
	}
	if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("Other", "91")); rr.Code != http.StatusSeeOther {
		t.Fatalf("second trunk: %d %s", rr.Code, rr.Body)
	}
	if _, ok := s.config().TrunkByIDAny(2); !ok {
		t.Fatal("second trunk should have id 2")
	}

	if err := st.SaveTrunkRoute(store.TrunkRoute{TrunkID: 1, RouteType: "extension", RouteTarget: "110"}); err != nil {
		t.Fatal(err)
	}
	if rr := post(t, s, cookie, "/trunks/delete", url.Values{"id": {"1"}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d %s", rr.Code, rr.Body)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("trunk file still there after delete")
	}
	if _, ok := s.config().TrunkByIDAny(1); ok {
		t.Error("deleted trunk still loaded")
	}
	if rt, _ := st.GetTrunkRoute(1); rt.RouteType != "all" {
		t.Errorf("route of the deleted trunk kept: %+v", rt)
	}
}

func TestTrunkFormRejectsWhatCannotWork(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	for name, mod := range map[string]func(url.Values){
		"no name":                 func(f url.Values) { f.Set("name", "") },
		"one-digit prefix":        func(f url.Values) { f.Set("prefix", "9") },
		"prefix out of range":     func(f url.Values) { f.Set("prefix", "89") },
		"letters in prefix":       func(f url.Values) { f.Set("prefix", "9a") },
		"server with path":        func(f url.Values) { f.Set("server", "sip.example.net/x") },
		"bad transport":           func(f url.Values) { f.Set("transport", "sctp") },
		"register needs username": func(f url.Values) { f.Set("username", "") },
		"bad ping interval":       func(f url.Values) { f.Set("keepalive_seconds", "-5") },
		"bad inbound network":     func(f url.Values) { f.Set("inbound_hosts", "10.0.0.0/99") },
	} {
		f := trunkFormValues("Provider", "90")
		mod(f)
		if rr := post(t, s, cookie, "/trunks/save", f); rr.Code == http.StatusSeeOther {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(s.config().Trunks) != 0 {
		t.Fatalf("rejected forms left trunks: %+v", s.config().Trunks)
	}
	if entries, _ := os.ReadDir(filepath.Join(filepath.Dir(s.cfgPath), "trunks")); len(entries) != 0 {
		t.Errorf("rejected forms left files: %v", entries)
	}
}

func TestConfigTomlTrunkIsReadOnlyInWebUI(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	cfgText := "[web]\nsession_secret = \"secret\"\n\n[[trunks]]\nname = \"FromFile\"\nprefix = \"7\"\nserver = \"sip.example.org\"\nenabled = true\n"
	if err := os.WriteFile(s.cfgPath, []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.reload(); err != nil {
		t.Fatal(err)
	}
	form := trunkFormValues("Changed", "7")
	form.Set("id", "1")
	if rr := post(t, s, cookie, "/trunks/save", form); rr.Code == http.StatusSeeOther {
		t.Error("a config.toml trunk was changed from the web UI")
	}
	if rr := post(t, s, cookie, "/trunks/delete", url.Values{"id": {"1"}}); rr.Code == http.StatusSeeOther {
		t.Error("a config.toml trunk was deleted from the web UI")
	}
	// A web trunk added next to it gets a free ID.
	if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("Web", "90")); rr.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rr.Code, rr.Body)
	}
	if tr, ok := s.config().TrunkByIDAny(2); !ok || tr.Name != "Web" {
		t.Fatalf("web trunk = %+v %v", tr, ok)
	}
	page := get(t, s, cookie, "/trunks")
	if !strings.Contains(page, "FromFile") || !strings.Contains(page, "config.toml") {
		t.Error("trunks page should show the config.toml trunk as defined there")
	}
}

func TestTrunkAndExtensionStatusTables(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	report := pbx.StatusReport{
		RegisteredCount: 1,
		Extensions: []pbx.ExtensionStatus{
			{Extension: "110", DisplayName: "Desk", Registered: true, ActiveCalls: 1, InCallWith: "0123"},
			{Extension: "111", DisplayName: "Hall"},
		},
		Registrations: []registrar.Registration{{
			Extension: "110", Contact: "192.0.2.125:60386", Source: "192.0.2.125:60386",
			Transport: "UDP", UserAgent: "Phone <b>9</b>", Since: now.Add(-90 * time.Second), Expires: now.Add(50 * time.Second),
		}},
		Trunks: []trunk.Status{
			{ID: 1, Name: "Provider", Prefix: "9", Server: "sip.example.net", Transport: "udp", Register: true, Keepalive: "options",
				State: trunk.StateRegistered, Since: now.Add(-time.Hour), LastCheck: now.Add(-time.Hour), Detail: "expiry 600s"},
			{ID: 2, Name: "Backup", Prefix: "8", Server: "sip.other.net", Transport: "udp", Keepalive: "options",
				State: trunk.StateUnreachable, Detail: "no answer"},
		},
		BridgedCalls: []call.CallSnapshot{{CallerExt: "110", CalleeExt: "90123", Trunk: "Provider", Since: now.Add(-2 * time.Minute)}},
	}
	if n := report.TrunksConnected(); n != 1 {
		t.Fatalf("TrunksConnected = %d, want 1", n)
	}
	trunks := trunkStatusTable(report, now)
	for _, want := range []string{"Provider", "registered", "badge-online", "Backup", "unreachable", "badge-error", "no answer", "expiry 600s"} {
		if !strings.Contains(trunks, want) {
			t.Errorf("trunk table lacks %q", want)
		}
	}
	exts := extensionLinesTable(report, now)
	for _, want := range []string{"192.0.2.125:60386", "UDP", "Phone &lt;b&gt;9&lt;/b&gt;", "1m ago", "in 50s", "offline", "0123"} {
		if !strings.Contains(exts, want) {
			t.Errorf("extension table lacks %q", want)
		}
	}
	if strings.Contains(exts, "<b>9</b>") {
		t.Error("user agent must be escaped")
	}
	report.BridgedCalls = append(report.BridgedCalls, call.CallSnapshot{CallerExt: "111", CalleeExt: "112", HoldActive: true, Since: now.Add(-5 * time.Second)})
	report.ParkedSlots = []string{"701"}
	calls := activeCallsPanel(report, now)
	for _, want := range []string{"<td>110</td><td>90123</td><td>Provider</td><td>connected</td><td>2m", "<td>111</td><td>112</td><td>—</td><td>on hold</td>", "Parked in 701"} {
		if !strings.Contains(calls, want) {
			t.Errorf("active calls lack %q:\n%s", want, calls)
		}
	}
}

func TestDashboardShowsTrunkTotals(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("Provider", "90")); rr.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rr.Code, rr.Body)
	}
	for _, path := range []string{"/", "/dashboard/fragment"} {
		page := get(t, s, cookie, path)
		for _, want := range []string{"Trunks configured", "Trunks connected", "Extensions registered"} {
			if !strings.Contains(page, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
	}
	if page := get(t, s, cookie, "/"); !strings.Contains(page, "<h2>Active calls</h2>") {
		t.Error("the dashboard lacks the active calls")
	}
}

// The Status page is gone: its address leads to the Dashboard, and Recordings is in
// the menu, between Voicemail and Extensions, for those who may open it.
func TestNavHasRecordingsNotStatus(t *testing.T) {
	s, _, _ := testWebServer(t)
	admin, viewer := loginAs(t, s, "admin"), loginAs(t, s, "viewer")
	for _, path := range []string{"/status", "/status/fragment"} {
		if code, _ := getStatus(t, s, admin, path); code != http.StatusFound {
			t.Errorf("%s: %d, want a redirect", path, code)
		}
	}
	page := get(t, s, admin, "/calls/recordings")
	if strings.Contains(page, `href="/status"`) {
		t.Error("the menu still has Status")
	}
	if !strings.Contains(page, `<a href="/voicemail">Voicemail</a>
    <a href="/calls/recordings" aria-current="page">Recordings</a>
    <a href="/extensions">Extensions</a>`) {
		t.Error("Recordings is not marked, between Voicemail and Extensions")
	}
	if strings.Contains(page, `<a href="/calls" aria-current`) {
		t.Error("Calls is marked on the Recordings page")
	}
	if strings.Contains(get(t, s, viewer, "/"), `href="/calls/recordings">Recordings`) {
		t.Error("users who may not open Recordings see it in the menu")
	}
}

// Registering and the OPTIONS keepalive are separate settings. The form says
// plainly that registering is what lets calls in, and new trunks do both.
func TestTrunkFormOffersRegistration(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	page := get(t, s, cookie, "/trunks")
	for _, want := range []string{"Register with the provider (needed to receive calls",
		`<input type="checkbox" name="register" value="1" checked>`,
		`<option value="options" selected>`, "Keepalive interval"} {
		if !strings.Contains(page, want) {
			t.Errorf("trunk form lacks %q", want)
		}
	}

	// Register without the keepalive, then the keepalive without registering.
	v := trunkFormValues("Provider", "90")
	v.Set("keepalive", "off")
	if rr := post(t, s, cookie, "/trunks/save", v); rr.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rr.Code, rr.Body)
	}
	if tr, _ := s.config().TrunkByIDAny(1); !tr.Registers() || tr.Pings() {
		t.Errorf("register only: Registers=%v Pings=%v", tr.Registers(), tr.Pings())
	}
	v = trunkFormValues("Other", "91")
	v.Del("register")
	if rr := post(t, s, cookie, "/trunks/save", v); rr.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rr.Code, rr.Body)
	}
	if tr, _ := s.config().TrunkByIDAny(2); tr.Registers() || !tr.Pings() {
		t.Errorf("keepalive only: Registers=%v Pings=%v", tr.Registers(), tr.Pings())
	}
}

func TestRowButtonsSideBySide(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("Provider", "90")); rr.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rr.Code, rr.Body)
	}
	page := get(t, s, cookie, "/trunks")
	if !strings.Contains(page, `<td class="cell-detail">`+config.TrunkSourceWeb+`</td><td><div class="row-actions"><a`) {
		t.Error("Edit and Delete are not side by side in a column after Defined in")
	}
	if !strings.Contains(page, "<th>Defined in</th><th>Actions</th>") {
		t.Error("no Actions column")
	}
}

// "All extensions" has no target: an earlier one is dropped, not kept unseen.
func TestAllExtensionsRouteDropsTarget(t *testing.T) {
	s, st, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("Provider", "90")); rr.Code != http.StatusSeeOther {
		t.Fatalf("add: %d %s", rr.Code, rr.Body)
	}
	for _, tc := range []struct{ kind, want string }{{"extension", "110"}, {"all", ""}} {
		v := url.Values{"trunk_id": {"1"}, "route_type": {tc.kind}, "route_target": {"110"}}
		if rr := post(t, s, cookie, "/trunks/route", v); rr.Code != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", tc.kind, rr.Code, rr.Body)
		}
		rt, err := st.GetTrunkRoute(1)
		if err != nil || rt == nil || rt.RouteType != tc.kind || rt.RouteTarget != tc.want {
			t.Errorf("%s: saved %+v (%v), want target %q", tc.kind, rt, err, tc.want)
		}
		want := `<input class="dest-other" name="route_target_other" autocomplete="off" aria-label="Another number" placeholder="with the trunk's prefix, e.g. 9001632960123" value="110">`
		if tc.want == "" {
			want = `<select name="route_target" class="dest-kind" autocomplete="off"><option value="" selected>All extensions</option>`
		}
		if page := get(t, s, cookie, "/trunks?rule=1"); !strings.Contains(page, want) {
			t.Errorf("%s: the page does not show %q as chosen", tc.kind, tc.want)
		}
	}
}

func TestTrunkPrefixDropdownOffersOnlyUnused(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	for _, p := range []string{"90", "93"} {
		if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("T"+p, p)); rr.Code != http.StatusSeeOther {
			t.Fatalf("add %s: %d %s", p, rr.Code, rr.Body)
		}
	}
	offered := func(path string) string {
		_, rest, ok := strings.Cut(get(t, s, cookie, path), `<select name="prefix" required>`)
		if !ok {
			t.Fatalf("%s: no prefix dropdown", path)
		}
		list, _, _ := strings.Cut(rest, "</select>")
		return list
	}
	add := offered("/trunks")
	if strings.Contains(add, `"90"`) || strings.Contains(add, `"93"`) || strings.Count(add, "<option") != 8 {
		t.Errorf("new trunk is offered %s", add)
	}
	edit := offered("/trunks?edit=2") // its own prefix stays, the other trunk's is not offered
	if strings.Contains(edit, `"90"`) || !strings.Contains(edit, `value="93" selected`) || strings.Count(edit, "<option") != 9 {
		t.Errorf("trunk 93 is offered %s", edit)
	}
	old := prefixSelect(s.config(), config.TrunkConfig{ID: 1, Prefix: "9"}, true)
	if !strings.Contains(old, `<option value="">Choose (9 does not work)`) || strings.Contains(old, "selected") {
		t.Errorf("trunk with an old prefix is offered %s", old)
	}
}

func TestEmergencyTrunkPreference(t *testing.T) {
	s, st, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	s.config().Security.EmergencyNumbers = []string{"999", "112"}
	for _, p := range []string{"90", "91"} {
		if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("T"+p, p)); rr.Code != http.StatusSeeOther {
			t.Fatalf("add %s: %d", p, rr.Code)
		}
	}
	if rr := post(t, s, cookie, "/trunks/emergency", url.Values{"trunk": {"7"}}); rr.Code == http.StatusSeeOther {
		t.Error("a trunk that does not exist was accepted")
	}
	if rr := post(t, s, cookie, "/trunks/emergency", url.Values{"trunk": {"2"}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", rr.Code, rr.Body)
	}
	if o, _ := st.Options(); o.EmergencyTrunk != 2 {
		t.Fatalf("stored trunk = %d", o.EmergencyTrunk)
	}
	if page := get(t, s, cookie, "/trunks"); !strings.Contains(page, `<option value="2" selected>T91 (91)</option>`) {
		t.Error("the page does not show the chosen trunk")
	}
	if rr := post(t, s, cookie, "/trunks/delete", url.Values{"id": {"2"}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rr.Code)
	}
	if o, _ := st.Options(); o.EmergencyTrunk != 0 {
		t.Error("the preference for a deleted trunk was kept")
	}
}

// Inbound routing has its own panel: each rule names its trunk, can move to another
// trunk without a rule, and is deleted on its own.
func TestInboundRoutingRules(t *testing.T) {
	s, st, _ := testWebServer(t)
	s.config().Features.VoicemailLeave = "*71"
	saveExt(t, s, config.Extension{Extension: "101", DisplayName: "Andy", Voicemail: true})
	cookie := loginAs(t, s, "admin")
	for _, p := range []string{"90", "91"} {
		if rr := post(t, s, cookie, "/trunks/save", trunkFormValues("T"+p, p)); rr.Code != http.StatusSeeOther {
			t.Fatalf("add %s: %d %s", p, rr.Code, rr.Body)
		}
	}
	trunkChoices := func(page string) string {
		_, list, _ := strings.Cut(page, `<select name="trunk_id" required>`)
		list, _, _ = strings.Cut(list, "</select>")
		return list
	}
	page := get(t, s, cookie, "/trunks")
	if strings.Contains(page, "<th>Inbound route</th>") || !strings.Contains(page, "<h2>Inbound routing</h2>") {
		t.Fatal("the rules are not in a panel of their own")
	}
	if c := trunkChoices(page); !strings.Contains(c, "T90 (90)") || !strings.Contains(c, "T91 (91)") {
		t.Fatalf("trunks offered: %s", c)
	}
	for _, kind := range []string{`<option value="ext">Extension</option>`, `<option value="vm">Voicemail</option>`, `<option value="no-answer">No answer</option>`,
		`<select name="no_answer_vm" class="dest-item dest-vm"`, `<option value="*71101">101 – Andy</option>`} {
		if !strings.Contains(page, kind) {
			t.Errorf("form lacks %s", kind)
		}
	}

	rule := url.Values{"trunk_id": {"2"}, "route_target": {"ext"}, "route_target_ext": {"101"},
		"no_answer": {"vm"}, "no_answer_vm": {"*71101"}, "closed": {store.ClosedNoAnswer}}
	if rr := post(t, s, cookie, "/trunks/route", rule); rr.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", rr.Code, rr.Body)
	}
	if rt, _ := st.GetTrunkRoute(2); rt == nil || rt.RouteType != "extension" || rt.RouteTarget != "101" || rt.NoAnswer != "*71101" || rt.Closed != store.ClosedNoAnswer {
		t.Fatalf("rule = %+v", rt)
	}
	if must(st.HasTrunkRoute(1)) {
		t.Fatal("trunk 1 got a rule too")
	}
	page = get(t, s, cookie, "/trunks")
	if !strings.Contains(page, "<td>T91 (91)</td><td>101 – Andy</td><td>voicemail of 101 – Andy</td><td>No answer</td>") {
		t.Error("the rule is not listed as saved")
	}
	if !strings.Contains(page, "<th>If nobody answers (when open)</th>") || !strings.Contains(page, "<label>If nobody answers (when open)</label>") {
		t.Error("the rule does not say that If nobody answers is for when open")
	}
	if c := trunkChoices(page); strings.Contains(c, "T91") || !strings.Contains(c, "T90") {
		t.Errorf("a trunk with a rule is offered for a new one: %s", c)
	}

	// Moved to trunk 1 by its edit form.
	rule.Set("old_trunk_id", "2")
	rule.Set("trunk_id", "1")
	if rr := post(t, s, cookie, "/trunks/route", rule); rr.Code != http.StatusSeeOther {
		t.Fatalf("move: %d %s", rr.Code, rr.Body)
	}
	if a := must(st.GetTrunkRoute(1)); a == nil || a.RouteTarget != "101" || must(st.HasTrunkRoute(2)) {
		t.Fatalf("after moving: trunk 1 %+v, trunk 2 still has one: %v", a, must(st.HasTrunkRoute(2)))
	}
	// Not onto a trunk that has a rule of its own.
	if rr := post(t, s, cookie, "/trunks/route", url.Values{"trunk_id": {"2"}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("rule for 2: %d %s", rr.Code, rr.Body)
	}
	rule.Set("old_trunk_id", "1")
	rule.Set("trunk_id", "2")
	for name, v := range map[string]url.Values{
		"onto a trunk with a rule": rule,
		"unknown trunk":            {"trunk_id": {"9"}},
		"kind without a choice":    {"trunk_id": {"1"}, "route_target": {"ext"}},
	} {
		if rr := post(t, s, cookie, "/trunks/route", v); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rr.Code)
		}
	}
	if a := must(st.GetTrunkRoute(1)); a == nil || a.RouteTarget != "101" {
		t.Fatalf("a refused move changed the rule: %+v", a)
	}
	if rr := post(t, s, cookie, "/trunks/route/delete", url.Values{"trunk_id": {"1"}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", rr.Code)
	}
	if must(st.HasTrunkRoute(1)) {
		t.Fatal("deleted rule still there")
	}
}

func must[T any](v T, _ error) T { return v }
