package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.2.6beta", "v0.2.5beta", true},
		{"v0.2.5beta", "v0.2.5beta", false},
		{"v0.2.5beta", "v0.2.6beta", false},
		{"v0.2.5", "v0.2.5beta", true},
		{"v0.2.5beta", "v0.2.5alpha", true},
		{"v0.2.5rc1", "v0.2.5beta", true},
		{"v0.3.0alpha", "v0.2.9", true},
		{"v1.0", "v0.9.9", true},
		{"v0.10.0beta", "v0.9.0beta", true},
		{"v0.2.5beta", "dev", true},
		{"nonsense", "v0.1.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// release serves a release whose program file for this system is a script that
// reports version when run with -version.
func release(t *testing.T, tag, reports string, badSum bool) (*httptest.Server, *Checker) {
	t.Helper()
	name := AssetName(runtime.GOOS, runtime.GOARCH)
	prog := []byte("#!/bin/sh\necho " + reports + "\n")
	sum := sha256.Sum256(prog)
	sums := hex.EncodeToString(sum[:]) + "  " + name + "\n" + strings.Repeat("0", 64) + "  other\n"
	if badSum {
		sums = strings.Repeat("1", 64) + "  " + name + "\n"
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "html_url": srv.URL + "/page", "assets": []map[string]string{
				{"name": name, "browser_download_url": srv.URL + "/bin"},
				{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/sums"},
			}})
		case "/bin":
			_, _ = w.Write(prog)
		case "/sums":
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &Checker{Current: "v0.2.5beta", API: srv.URL + "/latest"}
}

func runningProgram(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "voip-server")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\necho v0.2.5beta\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestCheckAndInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test program is a shell script")
	}
	_, c := release(t, "v0.2.6beta", "v0.2.6beta", false)
	r := c.Check(context.Background())
	if r.Err != "" || r.Latest == nil || r.Latest.Tag != "v0.2.6beta" || !r.Newer || c.Last().Checked.IsZero() {
		t.Fatalf("check = %+v", r)
	}
	exe := runningProgram(t)
	if err := c.Install(context.Background(), r.Latest, exe); err != nil {
		t.Fatal(err)
	}
	if out, _ := os.ReadFile(exe); !strings.Contains(string(out), "v0.2.6beta") {
		t.Fatalf("installed program: %s", out)
	}
	if out, _ := os.ReadFile(exe + ".previous"); !strings.Contains(string(out), "v0.2.5beta") {
		t.Fatalf("previous program not kept: %s", out)
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Error("the download was left behind")
	}
}

// A download that does not match SHA256SUMS, or a program that is not the version
// it was released as, leaves the running program alone.
func TestInstallRefusesWhatDoesNotCheckOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test program is a shell script")
	}
	for name, tc := range map[string]struct {
		reports string
		badSum  bool
		want    string
	}{
		"checksum": {"v0.2.6beta", true, "does not match SHA256SUMS"},
		"version":  {"v0.2.4beta", false, "not v0.2.6beta"},
	} {
		_, c := release(t, "v0.2.6beta", tc.reports, tc.badSum)
		r := c.Check(context.Background())
		exe := runningProgram(t)
		err := c.Install(context.Background(), r.Latest, exe)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
		if out, _ := os.ReadFile(exe); !strings.Contains(string(out), "v0.2.5beta") {
			t.Errorf("%s: the running program was replaced", name)
		}
		for _, extra := range []string{".new", ".previous"} {
			if _, err := os.Stat(exe + extra); !os.IsNotExist(err) {
				t.Errorf("%s: %s left behind", name, extra)
			}
		}
	}
}

func TestCheckFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad" {
			fmt.Fprint(w, `{"tag_name":"latest"}`)
			return
		}
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer srv.Close()
	for _, path := range []string{"/denied", "/bad"} {
		c := &Checker{Current: "v0.2.5beta", API: srv.URL + path}
		if r := c.Check(context.Background()); r.Err == "" || r.Latest != nil || r.Newer {
			t.Errorf("%s: %+v", path, r)
		}
	}
	_, c := release(t, "v0.2.5beta", "v0.2.5beta", false)
	if r := c.Check(context.Background()); r.Newer || r.Err != "" {
		t.Errorf("same version: %+v", r)
	}
}
