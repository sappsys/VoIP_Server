package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/pbx"
)

func post(t *testing.T, s *Server, cookie *http.Cookie, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	return rr
}

func TestFormsRejectWhatCannotWork(t *testing.T) {
	s, st, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	for _, tc := range []struct {
		name, path string
		form       url.Values
		ok         bool
	}{
		{"path traversal", "/extensions/save", url.Values{"extension": {"../evil"}, "password": {"x"}}, false},
		{"hunt number outside dial plan", "/hunt/save", url.Values{"number": {"200"}}, false},
		{"hunt group", "/hunt/save", url.Values{"number": {"500"}, "members": {"101, 102"}}, true},
		{"duplicate hunt group", "/hunt/save", url.Values{"number": {"500"}}, false},
		{"conference without PIN", "/conferences/save", url.Values{"number": {"600"}}, true},
		{"PIN nobody can dial", "/conferences/save", url.Values{"number": {"601"}, "pin": {"abc"}}, false},
		{"bad multicast address", "/paging/save", url.Values{"code": {"81"}, "mode": {"multicast"}, "multicast_address": {"10.0.0.1:10000"}}, false},
		{"multicast", "/paging/save", url.Values{"code": {"*81"}, "mode": {"multicast"}, "multicast_address": {"224.0.1.100:10000"}}, true},
		{"bad multicast channel", "/paging/save", url.Values{"code": {"82"}, "mode": {"multicast"}, "multicast_address": {"224.0.1.100:10000"}, "phones": {"yealink"}, "channel": {"31"}}, false},
		{"channel without phones", "/paging/save", url.Values{"code": {"82"}, "mode": {"multicast"}, "multicast_address": {"224.0.1.100:10000"}, "channel": {"1"}}, false},
		{"unknown phones", "/paging/save", url.Values{"code": {"82"}, "mode": {"multicast"}, "multicast_address": {"224.0.1.100:10000"}, "phones": {"nokia"}}, false},
		{"multicast channel", "/paging/save", url.Values{"code": {"83"}, "mode": {"multicast"}, "multicast_address": {"224.0.1.100:10000"}, "phones": {"yealink"}, "channel": {"30"}}, true},
		{"bad multicast codec", "/paging/save", url.Values{"code": {"82"}, "mode": {"multicast"}, "multicast_address": {"224.0.1.100:10000"}, "codec": {"opus"}}, false},
		{"route without target", "/trunks/route", url.Values{"trunk_id": {"1"}, "route_type": {"extension"}}, false},
	} {
		rr := post(t, s, cookie, tc.path, tc.form)
		if ok := rr.Code == http.StatusSeeOther; ok != tc.ok {
			t.Errorf("%s: status %d %s", tc.name, rr.Code, rr.Body)
		}
	}
	g, err := st.GetHuntGroupByNumber("500")
	if err != nil || g == nil {
		t.Fatal("hunt group missing")
	}
	if m, _ := st.HuntMembers(g.ID); len(m) != 2 {
		t.Errorf("members %v", m)
	}
}

func TestVideoCheckbox(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	form := url.Values{"extension": {"101"}, "password": {"x"}, "enabled": {"1"}, "video_enabled": {"1"}}
	for _, want := range []bool{true, false} {
		if rr := post(t, s, cookie, "/extensions/save", form); rr.Code != http.StatusSeeOther {
			t.Fatalf("status %d %s", rr.Code, rr.Body)
		}
		exts, err := s.loadExtensions()
		if err != nil || exts["101"].VideoEnabled != want {
			t.Fatalf("video %+v %v, want %v", exts["101"], err, want)
		}
		form.Del("video_enabled")
	}
}

func TestReloadReportsErrorsAndKeepsRunning(t *testing.T) {
	s, _, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	if err := config.SaveExtension(s.extDir, &config.Extension{Extension: "101", Password: "x", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	before := s.config()
	if err := os.WriteFile(filepath.Join(s.extDir, "102.toml"), []byte("broken ="), 0o600); err != nil {
		t.Fatal(err)
	}
	rr := post(t, s, cookie, "/reload", nil)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "102.toml") {
		t.Errorf("status %d %s, want the broken file named", rr.Code, rr.Body)
	}
	if s.config() != before {
		t.Error("half of a broken configuration was applied")
	}
}

func TestSessionEndsWithUser(t *testing.T) {
	s, st, _ := testWebServer(t)
	cookie := loginAs(t, s, "viewer")
	get := func() int {
		req := httptest.NewRequest(http.MethodGet, "/extensions", nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		return rr.Code
	}
	if code := get(); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	u, _ := st.GetWebUserByUsername("viewer")
	if err := st.DeleteWebUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if code := get(); code != http.StatusSeeOther {
		t.Errorf("deleted user still has access: %d", code)
	}
}

func TestLastAdminStays(t *testing.T) {
	s, st, _ := testWebServer(t)
	cookie := loginAs(t, s, "admin")
	u, _ := st.GetWebUserByUsername("admin")
	id := itoa(u.ID)
	if rr := post(t, s, cookie, "/users/delete", url.Values{"id": {id}}); rr.Code != http.StatusBadRequest {
		t.Errorf("delete: status %d", rr.Code)
	}
	if rr := post(t, s, cookie, "/users/save", url.Values{"id": {id}, "username": {"admin"}, "role": {"user"}}); rr.Code != http.StatusBadRequest {
		t.Errorf("demote: status %d", rr.Code)
	}
}

func TestPublishedSecretIsNotUsed(t *testing.T) {
	for _, secret := range []string{"", publishedSecret} {
		if got := sessionSecret(secret, nil); got == secret || len(got) < 20 {
			t.Errorf("secret %q", got)
		}
	}
	if got := sessionSecret("own", nil); got != "own" {
		t.Errorf("secret %q", got)
	}
}

func TestStatusFilterSurvivesRefresh(t *testing.T) {
	s, _, _ := testWebServer(t)
	srv, err := pbx.New(&config.Config{Server: config.ServerConfig{BindHost: "127.0.0.1", BindPort: 5099, Transport: "udp"}}, t.TempDir(), s.extDir, nil, s.store, nil)
	if err != nil {
		t.Skip("no PBX without sockets:", err)
	}
	defer srv.Close()
	s.pbx = srv
	if html := s.statusPageHTML(`a"b&c`, 5, false); !strings.Contains(html, `data-src="/status/fragment?filter=a%22b%26c"`) {
		t.Errorf("fragment address is broken:\n%.600s", html)
	}
}
