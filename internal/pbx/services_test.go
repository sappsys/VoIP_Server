package pbx

import (
	"slices"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/trunk"
)

func TestTrunkWatchAlertsOnceAndOnRecovery(t *testing.T) {
	var w trunkWatch
	t0 := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	check := func(state string, after time.Duration, want string) {
		t.Helper()
		got := ""
		for _, a := range w.check([]trunk.Status{{ID: 1, Name: "A", State: state}}, 2*time.Minute, t0.Add(after)) {
			got += a.Event
		}
		if got != want {
			t.Fatalf("%s after %s: alert %q, want %q", state, after, got, want)
		}
	}
	check(trunk.StateRegistered, 0, "")
	check(trunk.StateUnreachable, time.Minute, "")
	check(trunk.StateRegistered, 90*time.Second, "") // a short outage is not reported
	check(trunk.StateRegisterFailed, 3*time.Minute, "")
	check(trunk.StateChecking, 4*time.Minute, "") // trying again is not an answer
	check(trunk.StateUnreachable, 5*time.Minute, "trunk_down")
	check(trunk.StateUnreachable, 6*time.Minute, "")
	check(trunk.StateRegistered, 7*time.Minute, "trunk_up")
	if got := w.check(nil, 0, t0); len(got) != 0 || len(w.down) != 0 {
		t.Fatalf("deleted trunk: %v %v", got, w.down)
	}
}

func TestEmergencyTrunkOrder(t *testing.T) {
	trunks := []config.TrunkConfig{{ID: 1}, {ID: 2}, {ID: 3}} // the enabled ones
	for _, tc := range []struct {
		name      string
		preferred int
		down      []int
		want      int
	}{
		{"no preference", 0, nil, 1},
		{"no preference, first down", 0, []int{1}, 2},
		{"preferred", 3, nil, 3},
		{"preferred down", 3, []int{3}, 1},
		{"preferred and first down", 3, []int{3, 1}, 2},
		{"preferred disabled or gone", 9, nil, 1},
		{"all down", 2, []int{1, 2, 3}, 2},
	} {
		down := map[int]bool{}
		for _, id := range tc.down {
			down[id] = true
		}
		if got := emergencyTrunk(trunks, tc.preferred, down); got.ID != tc.want {
			t.Errorf("%s: trunk %d, want %d", tc.name, got.ID, tc.want)
		}
	}
	if trunks[0].ID != 1 {
		t.Error("the configured order was changed")
	}
}

func TestMailboxSummaryAndClips(t *testing.T) {
	for _, tc := range []struct {
		fresh, heard int
		want         []string
	}{
		{0, 0, []string{"vm-youhave.wav", "vm-no.wav", "vm-messages.wav"}},
		{1, 0, []string{"vm-youhave.wav", "digits/1.wav", "vm-INBOX.wav", "vm-message.wav"}},
		{0, 42, []string{"vm-youhave.wav", "digits/40.wav", "digits/2.wav", "vm-Old.wav", "vm-messages.wav"}},
	} {
		if got := mailboxSummary(tc.fresh, tc.heard); !slices.Equal(got, tc.want) {
			t.Errorf("%d/%d: %v, want %v", tc.fresh, tc.heard, got, tc.want)
		}
	}
	if got := digitClips("+44*1"); !slices.Equal(got, []string{"digits/4.wav", "digits/4.wav", "digits/star.wav", "digits/1.wav"}) {
		t.Errorf("digitClips: %v", got)
	}
}

// Every prompt the PBX asks for has to be in the bundled sounds.
func TestPromptsExist(t *testing.T) {
	names := []string{"beep", "vm-mailboxfull", "vm-goodbye", "vm-theperson", "vm-isunavail", "vm-isonphone", "vm-intro", "vm-msgsaved", "vm-password", "vm-incorrect",
		"access-denied", "an-error-has-occurred", "feature-not-avail-line", "vm-unknown-caller", "vm-from-extension", "vm-from-phonenumber", "vm-repeat", "vm-prev", "vm-next",
		"vm-delete", "vm-deleted", "vm-nomore", "to-rerecord-announce", "vm-rec-unv", "vm-tooshort", "vm-review", "recorded", "vm-youhave", "vm-no", "vm-and", "vm-INBOX", "vm-Old",
		"vm-message", "vm-messages", "enter-ext-of-person", "option-is-invalid", "goodbye", "call-forwarding", "activated", "call-fwd-cancelled", "cannot-complete-as-dialed",
		"privacy-unident", "digits/star", "digits/pound"}
	for n := range 100 {
		for _, c := range countClips(n) {
			names = append(names, c[:len(c)-4])
		}
	}
	names = append(names, recordingSound[:len(recordingSound)-4])
	for _, n := range names {
		if !fileExists("../../assets/sounds/" + n + ".wav") {
			t.Errorf("no prompt %s", n)
		}
	}
}

func TestPrivacyHeader(t *testing.T) {
	for value, want := range map[string]bool{"id": true, "user;critical": true, "none": false, "session": false} {
		req := sip.NewRequest(sip.INVITE, sip.Uri{Host: "x"})
		req.AppendHeader(sip.NewHeader("Privacy", value))
		if privacyRequested(req) != want {
			t.Errorf("Privacy: %s = %v", value, !want)
		}
	}
}

func TestPINGuardLocksMailbox(t *testing.T) {
	var g pinGuard
	for range pinTries - 1 {
		g.tried("101", false)
	}
	if g.locked("101") {
		t.Fatal("locked too early")
	}
	g.tried("101", true)
	for range pinTries {
		g.tried("101", false)
	}
	if !g.locked("101") || g.locked("102") {
		t.Fatal("wrong mailbox locked")
	}
}
