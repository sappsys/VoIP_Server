package web

import (
	"bytes"
	"encoding/binary"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sappsys/VoIP_Server/internal/call"
)

func luminance(hex string) float64 {
	n, err := strconv.ParseUint(hex[1:], 16, 32)
	if err != nil || len(hex) != 7 {
		panic("bad colour " + hex)
	}
	lin := func(c uint64) float64 {
		v := float64(c&255) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(n>>16) + 0.7152*lin(n>>8) + 0.0722*lin(n)
}

// Every theme must be readable: WCAG AA asks for a contrast of 4.5 for text.
func TestThemesAreReadable(t *testing.T) {
	seen := map[string]bool{}
	for _, th := range themes {
		if seen[th.key] {
			t.Errorf("theme %s twice", th.key)
		}
		seen[th.key] = true
		for mode, p := range map[string]palette{"light": th.light, "dark": th.dark} {
			for _, c := range [][3]string{
				{"text on background", p.text, p.bg}, {"text on panel", p.text, p.surface}, {"text on inner panel", p.text, p.surface2},
				{"muted on background", p.muted, p.bg}, {"muted on panel", p.muted, p.surface}, {"muted on inner panel", p.muted, p.surface2},
				{"link on background", p.accent, p.bg}, {"link on panel", p.accent, p.surface}, {"link on inner panel", p.accent, p.surface2},
				{"button", p.onAccent, p.solid}, {"button under the pointer", p.onAccent, p.solidHover},
			} {
				a, b := luminance(c[1]), luminance(c[2])
				if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < 4.5 {
					t.Errorf("%s %s: %s contrast %.2f", th.key, mode, c[0], ratio)
				}
			}
		}
	}
}

func TestLookIsSavedPerUser(t *testing.T) {
	s, _, _ := testWebServer(t)
	admin, viewer := loginAs(t, s, "admin"), loginAs(t, s, "viewer")

	page := get(t, s, viewer, "/hunt")
	if !strings.Contains(page, "@media (prefers-color-scheme: dark){:root") || !strings.Contains(page, `<option value="auto" selected>`) {
		t.Error("the default is not Auto")
	}
	if !strings.Contains(page, `name="next" value="/hunt"`) {
		t.Error("the top bar choice does not return to the page")
	}

	rr := post(t, s, viewer, "/settings/look", url.Values{"theme": {"iris"}, "mode": {"dark"}})
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/settings" {
		t.Fatalf("save: %d %s", rr.Code, rr.Body)
	}
	iris, _ := themeByKey("iris")
	page = get(t, s, viewer, "/hunt")
	if !strings.Contains(page, "--bg:"+iris.dark.bg) || strings.Contains(page, "--bg:"+iris.light.bg) || strings.Contains(page, "prefers-color-scheme") {
		t.Error("the page is not dark iris")
	}
	if page = get(t, s, admin, "/hunt"); strings.Contains(page, "--bg:"+iris.dark.bg) {
		t.Error("one user's theme changed another's")
	}

	// The top bar changes only the mode.
	post(t, s, viewer, "/settings/look", url.Values{"mode": {"light"}, "next": {"/hunt"}})
	if page = get(t, s, viewer, "/settings"); !strings.Contains(page, "--bg:"+iris.light.bg) || !strings.Contains(page, `value="iris" checked`) {
		t.Error("changing the mode lost the theme")
	}

	// The sign-in page of this browser matches.
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	for _, c := range rr.Result().Cookies() {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "--bg:"+iris.dark.bg) {
		t.Error("the sign-in page ignores the cookie")
	}
	if strings.Contains(rec.Body.String()+page, "{{") {
		t.Error("a placeholder was left in a page")
	}

	for _, bad := range []url.Values{{"theme": {"nope"}}, {"mode": {"</style>"}}} {
		if rr := post(t, s, viewer, "/settings/look", bad); rr.Code != http.StatusBadRequest {
			t.Errorf("%v accepted: %d", bad, rr.Code)
		}
	}
	for _, next := range []string{"https://evil.example/", "//evil.example/", `/\evil.example/`, "/\t/evil.example", "javascript:alert(1)", ""} {
		if rr := post(t, s, viewer, "/settings/look", url.Values{"mode": {"dark"}, "next": {next}}); rr.Header().Get("Location") != "/settings" {
			t.Errorf("next %q redirects to %q", next, rr.Header().Get("Location"))
		}
	}
}

func testWAV(seconds int) []byte {
	n := uint32(seconds * 16000)
	b := []byte("RIFF")
	b = binary.LittleEndian.AppendUint32(b, 36+n)
	b = append(b, "WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00"...)
	b = binary.LittleEndian.AppendUint32(b, 8000)
	b = binary.LittleEndian.AppendUint32(b, 16000)
	b = append(b, "\x02\x00\x10\x00data"...)
	b = binary.LittleEndian.AppendUint32(b, n)
	return append(b, make([]byte, n)...)
}

func upload(t *testing.T, s *Server, cookie *http.Cookie, name string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/settings/moh/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	s.Handler().ServeHTTP(rr, req)
	return rr
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestMOHAdministration(t *testing.T) {
	s, _, _ := testWebServer(t)
	admin := loginAs(t, s, "admin")
	dir := s.mohDir()
	wav := testWAV(2)

	for _, name := range []string{"one.wav", "two.WAV", `C:\Music\Th\u00e9 "3".wav`} {
		if rr := upload(t, s, admin, name, wav); rr.Code != http.StatusSeeOther {
			t.Fatalf("upload %s: %d %s", name, rr.Code, rr.Body)
		}
	}
	names := dirNames(t, dir)
	if len(names) != 3 || !slices.Contains(names, "one.wav") || !slices.Contains(names, "two.wav") {
		t.Fatalf("files: %q", names)
	}
	third := names[slices.IndexFunc(names, func(n string) bool { return n != "one.wav" && n != "two.wav" })]
	if strings.ContainsAny(third, `"\/:`) {
		t.Errorf("unsafe name kept: %q", third)
	}

	for _, tc := range []struct {
		name string
		data []byte
	}{{"one.wav", wav}, {"ONE.wav", wav}, {"song.mp3", wav}, {"noise.wav", []byte("not music")}, {"cut.wav", wav[:1000]}, {".wav", wav}} {
		if rr := upload(t, s, admin, tc.name, tc.data); rr.Code != http.StatusBadRequest {
			t.Errorf("upload of %s: %d", tc.name, rr.Code)
		}
	}
	if got := dirNames(t, dir); !slices.Equal(got, names) {
		t.Errorf("a refused upload left something: %q", got)
	}

	playing := func(want ...string) {
		t.Helper()
		tracks, err := call.MOHTracks(dir)
		if err != nil {
			t.Fatal(err)
		}
		for i := range tracks {
			tracks[i] = filepath.Base(tracks[i])
		}
		if !slices.Equal(tracks, want) {
			t.Errorf("playing %q, want %q", tracks, want)
		}
	}
	if rr := post(t, s, admin, "/settings/moh/playlist", url.Values{"play": {"two.wav", "one.wav", "two.wav", "../../config.toml"}, "random": {"1"}}); rr.Code != http.StatusSeeOther {
		t.Fatalf("playlist: %d %s", rr.Code, rr.Body)
	}
	playing("two.wav", "one.wav")
	if rr := post(t, s, admin, "/settings/moh/playlist", url.Values{}); rr.Code != http.StatusBadRequest {
		t.Errorf("empty playlist accepted: %d", rr.Code)
	}
	if rr := upload(t, s, admin, "four.wav", wav); rr.Code != http.StatusSeeOther {
		t.Fatal(rr.Code)
	}
	playing("two.wav", "one.wav", "four.wav")

	page := get(t, s, admin, "/settings")
	if _, random, _ := call.MOHPlaylist(dir); !random || !strings.Contains(page, `name="random" value="1" checked`) {
		t.Error("random order was lost by the upload")
	}
	if !strings.Contains(page, "3 of 4 files play, 0:06 in all") {
		t.Error("the summary is wrong")
	}
	if i, j := strings.Index(page, `value="two.wav" aria-label`), strings.Index(page, `value="one.wav" aria-label`); i < 0 || j < i {
		t.Error("the table is not in playing order")
	}

	get404 := func(name string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/settings/moh/file?name="+url.QueryEscape(name), nil)
		req.AddCookie(admin)
		rr := httptest.NewRecorder()
		s.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Errorf("file %q: %d", name, rr.Code)
		}
	}
	for _, n := range []string{"../../config.toml", "playlist.txt", "", ".", "../moh/one.wav"} {
		get404(n)
		if rr := post(t, s, admin, "/settings/moh/delete", url.Values{"name": {n}}); rr.Code != http.StatusBadRequest {
			t.Errorf("delete %q: %d", n, rr.Code)
		}
	}
	if err := os.Symlink(s.cfgPath, filepath.Join(dir, "link.wav")); err != nil {
		t.Fatal(err)
	}
	get404("link.wav")
	if got := get(t, s, admin, "/settings/moh/file?download=1&name=one.wav"); got != string(wav) {
		t.Error("the download differs from the upload")
	}

	if rr := post(t, s, admin, "/settings/moh/playlist", url.Values{"play": {"two.wav", "one.wav", "four.wav"}}); rr.Code != http.StatusSeeOther {
		t.Fatal(rr.Code)
	}
	if _, random, _ := call.MOHPlaylist(dir); random {
		t.Error("random order cannot be switched off")
	}

	for _, n := range []string{"one.wav", "four.wav"} {
		if rr := post(t, s, admin, "/settings/moh/delete", url.Values{"name": {n}}); rr.Code != http.StatusSeeOther {
			t.Errorf("delete %s: %d %s", n, rr.Code, rr.Body)
		}
	}
	playing("two.wav")
	if rr := post(t, s, admin, "/settings/moh/delete", url.Values{"name": {"two.wav"}}); rr.Code != http.StatusBadRequest {
		t.Error("deleting the last playing file would switch on the ones not chosen")
	}
}

func TestMOHUploadLimit(t *testing.T) {
	s, _, _ := testWebServer(t)
	admin := loginAs(t, s, "admin")
	if rr := upload(t, s, admin, "big.wav", make([]byte, maxMOHUpload+2<<20)); rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "larger") {
		t.Errorf("%d %s", rr.Code, rr.Body)
	}
	if got := dirNames(t, s.mohDir()); len(got) != 0 {
		t.Errorf("left behind: %q", got)
	}
}

func TestMOHIsForAdmins(t *testing.T) {
	s, _, _ := testWebServer(t)
	admin, viewer := loginAs(t, s, "admin"), loginAs(t, s, "viewer")
	if rr := upload(t, s, admin, "one.wav", testWAV(1)); rr.Code != http.StatusSeeOther {
		t.Fatal(rr.Code)
	}
	if page := get(t, s, viewer, "/settings"); !strings.Contains(page, "Theme") || strings.Contains(page, "one.wav") {
		t.Error("the settings page of a user is wrong")
	}
	if rr := upload(t, s, viewer, "two.wav", testWAV(1)); rr.Code != http.StatusForbidden {
		t.Errorf("upload: %d", rr.Code)
	}
	for _, p := range []string{"/settings/moh/playlist", "/settings/moh/delete", "/settings/moh/file?name=one.wav"} {
		if rr := post(t, s, viewer, p, url.Values{"name": {"one.wav"}, "play": {"one.wav"}}); rr.Code != http.StatusForbidden {
			t.Errorf("%s: %d", p, rr.Code)
		}
	}
	if got := dirNames(t, s.mohDir()); !slices.Equal(got, []string{"one.wav"}) {
		t.Errorf("files: %q", got)
	}
}
