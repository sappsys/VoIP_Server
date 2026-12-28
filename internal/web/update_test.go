package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sappsys/VoIP_Server/internal/update"
	"github.com/sappsys/VoIP_Server/internal/version"
)

// fakeReleases publishes tag, with a program for this system that says it is tag.
func fakeReleases(t *testing.T, tag string) *update.Checker {
	t.Helper()
	name := update.AssetName(runtime.GOOS, runtime.GOARCH)
	prog := []byte("#!/bin/sh\necho " + tag + "\n")
	sum := sha256.Sum256(prog)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "html_url": srv.URL + "/notes", "assets": []map[string]string{
				{"name": name, "browser_download_url": srv.URL + "/bin"}, {"name": "SHA256SUMS", "browser_download_url": srv.URL + "/sums"}}})
		case "/bin":
			_, _ = w.Write(prog)
		case "/sums":
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  " + name + "\n"))
		}
	}))
	t.Cleanup(srv.Close)
	return &update.Checker{Current: version.Version, API: srv.URL + "/latest"}
}

func TestUpdatePanelAndInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test program is a shell script")
	}
	s, _, _ := testWebServer(t)
	admin, viewer := loginAs(t, s, "admin"), loginAs(t, s, "viewer")
	exe := filepath.Join(t.TempDir(), "voip-server")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan struct{}, 1)
	s.SetUpdates(fakeReleases(t, "v9.9.9"), exe, func() { restarted <- struct{}{} })

	page := get(t, s, admin, "/backup")
	if !strings.Contains(page, `<a href="/backup" aria-current="page">Backup/Update</a>`) || !strings.Contains(page, "Not checked yet") {
		t.Fatal("the page is not Backup/Update, or claims a check that was not made")
	}
	if strings.Contains(get(t, s, admin, "/"), "update-notice") {
		t.Error("the dashboard announces an update before any check")
	}
	if rr := post(t, s, viewer, "/backup/update/check", nil); rr.Code != http.StatusForbidden {
		t.Errorf("a user who is not an administrator checked: %d", rr.Code)
	}
	if rr := post(t, s, admin, "/backup/update/check", nil); rr.Code != http.StatusSeeOther {
		t.Fatalf("check: %d %s", rr.Code, rr.Body)
	}
	page = get(t, s, admin, "/backup")
	if !strings.Contains(page, "v9.9.9 is available") || !strings.Contains(page, `action="/backup/update/install"`) {
		t.Fatalf("the newer release is not offered:\n%s", page)
	}
	if d := get(t, s, admin, "/"); !strings.Contains(d, "An update is available: v9.9.9") || !strings.Contains(d, `href="/backup#update"`) {
		t.Error("the dashboard does not tell the administrator")
	}
	if d := get(t, s, viewer, "/"); !strings.Contains(d, "An update is available: v9.9.9") || strings.Contains(d, `href="/backup#update"`) {
		t.Error("the dashboard of other users does not tell, or links to a page they cannot open")
	}

	if rr := post(t, s, viewer, "/backup/update/install", url.Values{"tag": {"v9.9.9"}}); rr.Code != http.StatusForbidden {
		t.Errorf("a user who is not an administrator installed: %d", rr.Code)
	}
	if rr := post(t, s, admin, "/backup/update/install", url.Values{"tag": {"v9.9.8"}}); rr.Code != http.StatusBadRequest {
		t.Errorf("a release that was not offered was installed: %d", rr.Code)
	}
	if out, _ := os.ReadFile(exe); string(out) != "old" {
		t.Fatal("the program was replaced by a refused install")
	}
	rr := post(t, s, admin, "/backup/update/install", url.Values{"tag": {"v9.9.9"}})
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "v9.9.9 is installed and the PBX is restarting") {
		t.Fatalf("install: %d %s", rr.Code, rr.Body)
	}
	if out, _ := os.ReadFile(exe); !strings.Contains(string(out), "echo v9.9.9") {
		t.Fatal("the program was not replaced")
	}
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the PBX was not restarted")
	}
}

func TestUpdatePanelUpToDate(t *testing.T) {
	s, _, _ := testWebServer(t)
	admin := loginAs(t, s, "admin")
	s.SetUpdates(fakeReleases(t, version.Version), filepath.Join(t.TempDir(), "x"), nil)
	post(t, s, admin, "/backup/update/check", nil)
	page := get(t, s, admin, "/backup")
	if !strings.Contains(page, "Up to date") || strings.Contains(page, `action="/backup/update/install"`) {
		t.Error("the running release is offered as an update")
	}
	if strings.Contains(get(t, s, admin, "/"), "update-notice") {
		t.Error("the dashboard announces the running release")
	}
	if rr := post(t, s, admin, "/backup/update/install", url.Values{"tag": {version.Version}}); rr.Code != http.StatusBadRequest {
		t.Errorf("the running release was installed: %d", rr.Code)
	}
}
