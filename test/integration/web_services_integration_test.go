//go:build integration

package integration_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/web"
)

// webFor serves the web UI of a running PBX and signs in as an administrator.
func webFor(t *testing.T, pbx *testPBX) (base string, c *http.Client) {
	t.Helper()
	hash, err := store.HashPassword("secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := pbx.Store.UpsertWebUser("boss", hash, "admin"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Database: config.DatabaseConfig{Path: filepath.Join(pbx.Dir, "pbx.db")}, Web: config.WebConfig{SessionSecret: "s", SessionTTLHours: 1}}
	s := web.New(cfg, filepath.Join(pbx.Dir, "config.toml"), filepath.Join(pbx.Dir, "extensions"), "", pbx.Store, pbx.Srv, slog.New(slog.DiscardHandler))
	hs := httptest.NewServer(s.Handler())
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	c = &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if code := form(t, c, hs.URL+"/login", url.Values{"username": {"boss"}, "password": {"secret"}}); code != http.StatusSeeOther {
		t.Fatalf("login: %d", code)
	}
	return hs.URL, c
}

func form(t *testing.T, c *http.Client, url string, v url.Values) int {
	t.Helper()
	res, err := c.PostForm(url, v)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// REQ-VM: the web page rings a phone to record a greeting, and deletes messages.
func TestREQ_VM_WebGreetingAndDelete(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), ExtSetup: voicemailFor("110"), SoundsDir: soundsWith(t, nil)})
	base, c := webFor(t, pbx)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := phones(t, pbx, "110")[0]
	ch := b.answering()
	if code := form(t, c, base+"/voicemail/greeting/record", url.Values{"box": {"110"}, "phone": {"110"}}); code != http.StatusSeeOther {
		t.Fatalf("record: %d", code)
	}
	leg := awaitLeg(t, ch, "110")
	pb := startProbe(ctx, t, "110", leg, toneB)
	pb.mustHear(t, 440, "beep")
	time.Sleep(2 * time.Second)
	pb.pauseWriting()
	if err := sendDTMF(leg, "#"); err != nil {
		t.Fatal(err)
	}
	pb.mustHear(t, toneB, "greeting played back")
	mustEnd(t, leg, 6*time.Second, "after the greeting")
	greeting := filepath.Join(pbx.Dir, "voicemail", "110", "greeting.wav")
	if level, _ := wavLevel(t, greeting, toneB); level < audibleLevel {
		t.Fatalf("greeting level %.0f", level)
	}
	if code := form(t, c, base+"/voicemail/greeting/record", url.Values{"box": {"110"}, "phone": {"112"}}); code != http.StatusBadRequest {
		t.Fatalf("a phone that is not registered: %d", code)
	}

	file := filepath.Join(pbx.Dir, "voicemail", "110", "m.wav")
	writeSine(t, file, toneA, 2)
	if err := pbx.Store.AddVoicemail(store.VoicemailMessage{Mailbox: "110", Caller: "111", CreatedAt: time.Now(), Seconds: 2, File: "m.wav"}); err != nil {
		t.Fatal(err)
	}
	if code := form(t, c, base+"/voicemail/delete", url.Values{"id": {"1"}}); code != http.StatusSeeOther {
		t.Fatalf("delete: %d", code)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("audio of a deleted message is still there")
	}
	// Deleting the extension removes the mailbox: the number may be used again.
	if code := form(t, c, base+"/extensions/delete", url.Values{"extension": {"110"}}); code != http.StatusSeeOther {
		t.Fatalf("delete extension: %d", code)
	}
	if _, err := os.Stat(greeting); !os.IsNotExist(err) {
		t.Fatal("greeting of a deleted extension is still there")
	}
}

// REQ-SEC: the web login locks out an address after too many wrong passwords, also for
// the right password, but not a session that is open.
func TestREQ_SEC_WebLoginGuard(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts()})
	base, c := webFor(t, pbx)
	anon := &http.Client{CheckRedirect: c.CheckRedirect}
	for i := range 10 {
		if code := form(t, anon, base+"/login", url.Values{"username": {"boss"}, "password": {"x"}}); code != http.StatusOK {
			t.Fatalf("try %d: %d", i, code)
		}
	}
	if code := form(t, anon, base+"/login", url.Values{"username": {"boss"}, "password": {"secret"}}); code != http.StatusTooManyRequests {
		t.Fatalf("blocked login: %d, want 429", code)
	}
	if code := form(t, c, base+"/security/login/unblock", url.Values{"service": {"web"}, "addr": {"127.0.0.1"}}); code != http.StatusSeeOther {
		t.Fatalf("unblock: %d", code)
	}
	if code := form(t, anon, base+"/login", url.Values{"username": {"boss"}, "password": {"secret"}}); code != http.StatusSeeOther {
		t.Fatalf("after unblocking: %d", code)
	}
}

// REQ-VM: a phone can subscribe to its mailbox (message-summary).
func TestREQ_VM_Subscribe(t *testing.T) {
	pbx := startPBX(t, pbxOptions{Extensions: threeExts(), ExtSetup: voicemailFor("110")})
	if err := pbx.Store.AddVoicemail(store.VoicemailMessage{Mailbox: "110", Caller: "111", CreatedAt: time.Now(), Seconds: 2, File: "m.wav"}); err != nil {
		t.Fatal(err)
	}
	bodies := make(chan string, 8)
	ep := newSIPEndpoint(t, pbx.Port, "110", "testpass", func(req *sip.Request, tx sip.ServerTransaction) {
		if h := req.GetHeader("Subscription-State"); req.CallID().Value() == "mwi-1" && h != nil {
			bodies <- string(req.Body())
		}
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	})
	ep.h.register()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req := sip.NewRequest(sip.SUBSCRIBE, ep.h.uri("110"))
	req.AppendHeader(&sip.FromHeader{Address: sip.Uri{User: "110", Host: "127.0.0.1"}, Params: sip.NewParams()})
	req.From().Params.Add("tag", "mwi")
	req.AppendHeader(&sip.ToHeader{Address: ep.h.uri("110")})
	req.AppendHeader(sip.NewHeader("Call-ID", "mwi-1"))
	req.AppendHeader(sip.NewHeader("Event", "message-summary"))
	req.AppendHeader(sip.NewHeader("Expires", "600"))
	req.AppendHeader(&sip.ContactHeader{Address: sip.Uri{User: "110", Host: "127.0.0.1"}})
	tx, err := ep.client.TransactionRequest(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-tx.Responses():
		if res.StatusCode != sip.StatusOK {
			t.Fatalf("SUBSCRIBE: %d", res.StatusCode)
		}
	case <-ctx.Done():
		t.Fatal("no answer to SUBSCRIBE")
	}
	expect := func(want string) {
		t.Helper()
		for { // the first count may come twice, after registering and subscribing
			select {
			case got := <-bodies:
				if contains(got, want) {
					return
				}
			case <-time.After(4 * time.Second):
				t.Fatalf("no NOTIFY with %q", want)
			}
		}
	}
	expect("Voice-Message: 1/0")
	if err := pbx.Srv.MarkVoicemail(1, true); err != nil {
		t.Fatal(err)
	}
	expect("Voice-Message: 0/1")
}
