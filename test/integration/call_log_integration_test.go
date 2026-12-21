//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/diago"
)

// logBuffer collects the PBX log; the server writes from many goroutines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// callEnded waits for the "call ended" line of a call from one number to another.
func (b *logBuffer) callEnded(t *testing.T, from, to string, within time.Duration) string {
	t.Helper()
	re := regexp.MustCompile(`(?m)^.*msg="call ended" from=` + from + ` to=` + to + ` .*$`)
	var line string
	waitFor(within, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		line = re.FindString(b.buf.String())
		return line != ""
	})
	if line == "" {
		t.Fatalf("no \"call ended\" log line for %s -> %s", from, to)
	}
	return line
}

func mustHaveFields(t *testing.T, line string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(" "+line+" ", " "+w+" ") {
			t.Errorf("call ended line lacks %q:\n%s", w, line)
		}
	}
}

// An answered call logs who called whom, that it was answered and how long it lasted.
func TestCallEndedLogAnsweredCall(t *testing.T) {
	var logs logBuffer
	pbx := startPBX(t, pbxOptions{LogTo: &logs})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")

	answered := make(chan *diago.DialogServerSession, 1)
	p[1].serveAnswer(ctx, answered, true)
	out, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("callee did not answer")
	}
	time.Sleep(1200 * time.Millisecond)
	_ = out.Hangup(ctx)

	line := logs.callEnded(t, "111", "110", 5*time.Second)
	mustHaveFields(t, line, "level=INFO", "route=extension", "answered=true")
	if !regexp.MustCompile(` talk=[1-9][0-9]*s `).MatchString(line) {
		t.Errorf("talk time should be at least 1s:\n%s", line)
	}
	if !regexp.MustCompile(` ring=[0-9.]+(ms|s) `).MatchString(line) {
		t.Errorf("ring time missing:\n%s", line)
	}
	noCallsLeft(t, pbx)
}

// A call nobody picks up is logged as not answered, although the PBX itself
// answers the caller to play the busy tone.
func TestCallEndedLogUnansweredCall(t *testing.T) {
	var logs logBuffer
	pbx := startPBX(t, pbxOptions{LogTo: &logs, RingSecs: 2, BusySeconds: 1})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p := phones(t, pbx, "111", "110")
	p[1].ringingOnly()
	out, err := p[0].invite(ctx, "110", nil)
	if err != nil {
		t.Fatalf("caller must be answered to hear busy tone: %v", err)
	}
	mustEnd(t, out, 8*time.Second, "hangup after busy tone")

	line := logs.callEnded(t, "111", "110", 5*time.Second)
	mustHaveFields(t, line, "route=extension", "answered=false")
	if strings.Contains(line, " talk=") {
		t.Errorf("unanswered call must not report talk time:\n%s", line)
	}
	noCallsLeft(t, pbx)
}

// A call to the PBX itself (a conference) gives its route and duration but no
// answered field: there was no phone to answer it.
func TestCallEndedLogConferenceCall(t *testing.T) {
	var logs logBuffer
	pbx := startPBX(t, pbxOptions{
		LogTo:       &logs,
		Extensions:  map[string]string{"111": "testpass"},
		Conferences: []confSpec{{Number: "600", PIN: "1234", Max: 8}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	phone := newHandset(t, pbx.Port, "111", "testpass")
	phone.register()
	out, err := phone.invite(ctx, "600", nil)
	if err != nil {
		t.Fatalf("invite 111->600: %v", err)
	}
	time.Sleep(time.Second)
	_ = out.Hangup(ctx)

	line := logs.callEnded(t, "111", "600", 5*time.Second)
	mustHaveFields(t, line, "route=conference")
	if strings.Contains(line, " answered=") {
		t.Errorf("conference call must not report answered:\n%s", line)
	}
}
