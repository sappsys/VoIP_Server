package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestRefreshIntervalIsSavedPerUser(t *testing.T) {
	s, _, _ := testWebServer(t)
	admin, viewer := loginAs(t, s, "admin"), loginAs(t, s, "viewer")
	check := func(cookie *http.Cookie, seconds int, text string) {
		t.Helper()
		for _, path := range []string{"/", "/status"} {
			page := get(t, s, cookie, path)
			if !strings.Contains(page, fmt.Sprintf(`data-refresh="%d"`, seconds)) || !strings.Contains(page, text) {
				t.Errorf("%s does not refresh every %d s", path, seconds)
			}
		}
		if !strings.Contains(get(t, s, cookie, "/settings"), fmt.Sprintf(`<option value="%d" selected>`, seconds)) {
			t.Errorf("/settings does not show %d", seconds)
		}
	}
	check(viewer, 5, "refreshes every 5 seconds")

	// The theme and the interval share a row; saving one must keep the other.
	post(t, s, viewer, "/settings/look", url.Values{"theme": {"iris"}})
	check(viewer, 5, "refreshes every 5 seconds")
	for _, c := range []struct {
		seconds int
		text    string
	}{{30, "refreshes every 30 seconds"}, {1, "refreshes every second"}, {0, "automatic refresh is off"}} {
		rr := post(t, s, viewer, "/settings/refresh", url.Values{"seconds": {fmt.Sprint(c.seconds)}})
		if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/settings" {
			t.Fatalf("save: %d %s", rr.Code, rr.Body)
		}
		check(viewer, c.seconds, c.text)
	}
	post(t, s, viewer, "/settings/look", url.Values{"mode": {"dark"}})
	check(viewer, 0, "automatic refresh is off")
	if !strings.Contains(get(t, s, viewer, "/settings"), `value="iris" checked`) {
		t.Error("saving the interval lost the theme")
	}
	check(admin, 5, "refreshes every 5 seconds")

	for _, bad := range []string{"", "3", "-1", "0.1", "x"} {
		if rr := post(t, s, viewer, "/settings/refresh", url.Values{"seconds": {bad}}); rr.Code != http.StatusBadRequest {
			t.Errorf("%q accepted: %d", bad, rr.Code)
		}
	}
	check(viewer, 0, "automatic refresh is off")
}
