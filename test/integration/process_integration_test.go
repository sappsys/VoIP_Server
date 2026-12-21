//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/emiago/diago"
)

// The real program: it serves calls with a config file, and ends them when systemd
// stops it, so that no phone is left with a dead call.
func TestSIGTERMEndsCallsAndRestartKeepsPhones(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "voip-server")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/voip-server").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	sipPort := freeUDPPort(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	web := l.Addr().String()
	l.Close()

	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.toml", fmt.Sprintf("[server]\nbind_host = \"127.0.0.1\"\nbind_port = %d\nexternal_host = \"127.0.0.1\"\n[media]\nrtp_port_start = 16000\nrtp_port_end = 16015\n[web]\nlisten = %q\n", sipPort, web))
	for _, ext := range []string{"110", "111"} {
		write("extensions/"+ext+".toml", fmt.Sprintf("extension = %q\npassword = \"testpass\"\n", ext))
	}

	var log bytes.Buffer
	cmd := exec.Command(bin, "-config", filepath.Join(dir, "config.toml"))
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	if !waitFor(10*time.Second, func() bool {
		res, err := http.Get("http://" + web + "/login")
		if err != nil {
			return false
		}
		res.Body.Close()
		return res.StatusCode == http.StatusOK
	}) {
		t.Fatal("web interface did not come up")
	}

	p := phones(t, &testPBX{Port: sipPort}, "110", "111")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch := p[1].answering()
	out, err := p[0].invite(ctx, "111", nil)
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if err := out.Ack(ctx); err != nil {
		t.Fatal(err)
	}
	in := awaitLeg(t, ch, "111")
	for _, leg := range []diago.DialogSession{out, in} {
		if port := legMedia(leg).MediaSession().Raddr.Port; port < 16000 || port > 16015 {
			t.Errorf("server media on port %d, outside the configured range", port)
		}
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	mustEnd(t, out, 5*time.Second, "caller after SIGTERM")
	mustEnd(t, in, 5*time.Second, "callee after SIGTERM")
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("exit: %v\n%s", err, log.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server does not stop")
	}

	// After a restart the callee can be called although it has not registered again.
	again := exec.Command(bin, "-config", filepath.Join(dir, "config.toml"))
	if err := again.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Process.Kill(); _ = again.Wait() })
	if !waitFor(10*time.Second, func() bool {
		res, err := http.Get("http://" + web + "/login")
		if err != nil {
			return false
		}
		res.Body.Close()
		return true
	}) {
		t.Fatal("server does not start again")
	}
	if out, err = p[0].invite(ctx, "111", nil); err != nil {
		t.Fatalf("call after restart: %v", err)
	}
	if err := out.Ack(ctx); err != nil {
		t.Fatal(err)
	}
	awaitLeg(t, ch, "111")
}
