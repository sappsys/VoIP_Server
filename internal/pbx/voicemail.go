package pbx

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/recording"
	"github.com/sappsys/VoIP_Server/internal/router"
	"github.com/sappsys/VoIP_Server/internal/store"
)

const (
	beepSound = "beep.wav"
	// minMessage is the shortest message kept: callers often hang up at the beep.
	minMessage  = time.Second
	maxGreeting = 2 * time.Minute
	// Between keys of a number or PIN.
	keyPause = 3 * time.Second
)

// audio returns the directories of messages, greetings and recordings.
func (s *Server) audio() config.AudioPaths { return s.config().AudioPaths(s.cfgDir) }

// sounds are the paths of prompts in the sounds directory.
func (s *Server) sounds(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = s.soundPath(n)
	}
	return out
}

// digitClips spells a number.
func digitClips(number string) []string {
	var out []string
	for _, r := range number {
		switch {
		case r >= '0' && r <= '9':
			out = append(out, "digits/"+string(r)+".wav")
		case r == '*':
			out = append(out, "digits/star.wav")
		case r == '#':
			out = append(out, "digits/pound.wav")
		}
	}
	return out
}

// countClips says a number below 100.
func countClips(n int) []string {
	if n > 99 {
		n = 99
	}
	if n <= 20 {
		return []string{"digits/" + strconv.Itoa(n) + ".wav"}
	}
	clips := []string{"digits/" + strconv.Itoa(n/10*10) + ".wav"}
	if n%10 > 0 {
		clips = append(clips, "digits/"+strconv.Itoa(n%10)+".wav")
	}
	return clips
}

// answer answers a call for the PBX itself. Phones are still opening their audio path
// then, so it waits a moment before anything is played.
func (s *Server) answer(ctx context.Context, in *diago.DialogServerSession) error {
	if in.MediaSession() == nil {
		_ = in.Trying()
	}
	if err := call.AnswerSession(in); err != nil {
		s.log.Debug("answer failed", "from", in.FromUser(), "error", err)
		return err
	}
	select {
	case <-time.After(400 * time.Millisecond):
	case <-ctx.Done():
	}
	return nil
}

// hasMailbox reports whether an extension or hunt group takes messages.
func (s *Server) hasMailbox(number string) bool {
	if e := s.extensions()[number]; e != nil {
		return e.Enabled && e.Voicemail
	}
	return s.groupMailbox(number) != nil
}

// groupMailbox returns the hunt group with this number if it has a mailbox.
func (s *Server) groupMailbox(number string) *store.HuntGroup {
	if router.RouteDial(number, router.FeatureCodes{}).Kind != router.KindHunt {
		return nil
	}
	g, err := s.store.GetHuntGroupByNumber(number)
	if err != nil {
		s.log.Error("load hunt group", "number", number, "error", err)
		return nil
	}
	if g == nil || !g.Voicemail {
		return nil
	}
	return g
}

// groupMailboxesOf returns the groups whose messages are also for this extension.
func (s *Server) groupMailboxesOf(ext string) []string {
	list, err := s.store.GroupMailboxesOf(ext)
	if err != nil {
		s.log.Error("list group mailboxes", "extension", ext, "error", err)
	}
	return list
}

// opensWithoutPIN reports whether an extension's phone may open a mailbox just so: its
// own, that of a group it is in, and that of any group without a PIN.
func (s *Server) opensWithoutPIN(ext, mailbox string) bool {
	if mailbox == ext || slices.Contains(s.groupMailboxesOf(ext), mailbox) {
		return true
	}
	g := s.groupMailbox(mailbox)
	return g != nil && g.VoicemailPIN == ""
}

func (s *Server) mailboxPIN(mailbox string) string {
	if e := s.extensions()[mailbox]; e != nil {
		return e.VoicemailPIN
	}
	if g := s.groupMailbox(mailbox); g != nil {
		return g.VoicemailPIN
	}
	return ""
}

// notifyMailbox updates the message lights that a mailbox is shown on.
func (s *Server) notifyMailbox(mailbox string) {
	g := s.groupMailbox(mailbox)
	if g == nil {
		s.presence.NotifyMailbox(mailbox)
		return
	}
	members, err := s.store.HuntMembers(g.ID)
	if err != nil {
		s.log.Error("list hunt group members", "number", mailbox, "error", err)
	}
	s.RefreshLights(members)
}

// RefreshLights updates the message lights of extensions.
func (s *Server) RefreshLights(exts []string) {
	for _, ext := range exts {
		s.presence.NotifyMailbox(ext)
	}
}

func (s *Server) voicemailLimits() (perMessage time.Duration, perMailbox int) {
	v := s.config().Voicemail
	if v.MaxMessageSeconds <= 0 {
		v.MaxMessageSeconds = 180
	}
	if v.MaxMessages <= 0 {
		v.MaxMessages = 100
	}
	return time.Duration(v.MaxMessageSeconds) * time.Second, v.MaxMessages
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// takeMessage plays the greeting of a mailbox and records what the caller says.
func (s *Server) takeMessage(ctx context.Context, in *diago.DialogServerSession, mailbox string, d delivery, why reason) error {
	_ = s.calls.SetCallee(in.ID, "", nil) // the phone is free for another call
	s.setResult(in, store.ResultVoicemail)
	if err := s.answer(ctx, in); err != nil {
		return err
	}
	defer call.EndLeg(in, s.log)
	maxLen, maxCount := s.voicemailLimits()
	if fresh, heard, err := s.store.CountVoicemail(mailbox); err != nil || fresh+heard >= maxCount {
		s.log.Warn("mailbox is full", "mailbox", mailbox, "messages", fresh+heard, "error", err)
		call.PlayPrompts(ctx, in, s.log, s.sounds("vm-mailboxfull.wav", "vm-goodbye.wav")...)
		return nil
	}

	greeting := []string{s.audio().Greeting(mailbox)}
	if !fileExists(greeting[0]) && s.extensions()[mailbox] == nil { // a group
		greeting = s.sounds("vm-nobodyavail.wav", "vm-intro.wav")
	} else if !fileExists(greeting[0]) {
		state := "vm-isunavail.wav"
		if why == busy {
			state = "vm-isonphone.wav"
		}
		greeting = s.sounds(append(append([]string{"vm-theperson.wav"}, digitClips(mailbox)...), state, "vm-intro.wav")...)
	}
	// # skips the greeting, * is for the owner calling from elsewhere.
	key := call.AskKeys(ctx, in, greeting, call.KeyOpts{First: time.Millisecond}, s.log)
	if ctx.Err() != nil {
		return nil
	}
	if key == "*" {
		return s.openMailbox(ctx, in, mailbox, false)
	}

	dir := s.audio().Mailbox(mailbox)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.log.Error("voicemail", "error", err)
		call.PlayPrompts(ctx, in, s.log, s.sounds("an-error-has-occurred.wav")...)
		return nil
	}
	now := time.Now()
	file := fmt.Sprintf("%s-%09d.wav", now.UTC().Format("20060102-150405"), now.Nanosecond())
	w, err := recording.Create(s.audio().Message(mailbox, file))
	if err != nil {
		s.log.Error("voicemail", "error", err)
		call.PlayPrompts(ctx, in, s.log, s.sounds("an-error-has-occurred.wav")...)
		return nil
	}
	pressed := call.RecordLeg(ctx, in, w, s.soundPath(beepSound), maxLen, s.log)
	length, err := w.Close()
	if err != nil || length < minMessage {
		w.Discard()
		if err != nil {
			s.log.Error("voicemail not saved", "mailbox", mailbox, "error", err)
		}
		return nil
	}
	err = s.store.AddVoicemail(store.VoicemailMessage{
		Mailbox: mailbox, Caller: d.opts.CallerExt, CallerName: d.opts.CallerName,
		CreatedAt: now, Seconds: int(length.Round(time.Second) / time.Second), File: file,
	})
	if err != nil {
		w.Discard()
		s.log.Error("voicemail not saved", "mailbox", mailbox, "error", err)
		return nil
	}
	s.log.Info("voicemail left", "mailbox", mailbox, "from", d.opts.CallerExt, "length", length.Round(time.Second).String())
	s.notifyMailbox(mailbox)
	if pressed != 0 {
		call.PlayPrompts(ctx, in, s.log, s.sounds("vm-msgsaved.wav", "vm-goodbye.wav")...)
	}
	return nil
}

// pinGuard slows down guessing of mailbox PINs, which callers from outside can try.
type pinGuard struct {
	mu    sync.Mutex
	wrong map[string]int
	until map[string]time.Time
}

const (
	pinTries = 10 // wrong PINs in a row before a mailbox is closed to other phones
	pinPause = time.Hour
)

func (g *pinGuard) locked(mailbox string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Now().Before(g.until[mailbox])
}

func (g *pinGuard) tried(mailbox string, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok {
		delete(g.wrong, mailbox)
		return
	}
	if g.wrong == nil {
		g.wrong, g.until = map[string]int{}, map[string]time.Time{}
	}
	if g.wrong[mailbox]++; g.wrong[mailbox] >= pinTries {
		g.until[mailbox] = time.Now().Add(pinPause)
		delete(g.wrong, mailbox)
	}
}

// askPIN lets a caller into a mailbox that is not that of the calling phone.
func (s *Server) askPIN(ctx context.Context, in *diago.DialogServerSession, mailbox string) bool {
	pin := s.mailboxPIN(mailbox)
	if pin == "" || s.pins.locked(mailbox) {
		s.log.Info("mailbox refused", "mailbox", mailbox, "from", in.FromUser(), "pin", pin != "")
		call.PlayPrompts(ctx, in, s.log, s.sounds("access-denied.wav")...)
		return false
	}
	prompt := "vm-password.wav"
	for range 3 {
		keys := call.AskKeys(ctx, in, s.sounds(prompt), call.KeyOpts{First: 10 * time.Second, Next: keyPause, Done: func(k string) bool {
			return k[len(k)-1] == '#' || len(k) >= 16
		}}, s.log)
		if ctx.Err() != nil || keys == "" {
			return false
		}
		if keys[len(keys)-1] == '#' {
			keys = keys[:len(keys)-1]
		}
		ok := subtle.ConstantTimeCompare([]byte(keys), []byte(pin)) == 1
		s.pins.tried(mailbox, ok)
		if ok {
			return true
		}
		prompt = "vm-incorrect.wav"
		if s.pins.locked(mailbox) {
			break
		}
	}
	s.log.Warn("wrong voicemail PIN", "mailbox", mailbox, "from", in.FromUser())
	call.PlayPrompts(ctx, in, s.log, s.sounds("vm-goodbye.wav")...)
	return false
}

// openMailbox lets a caller listen to messages and record the greeting. The call must
// be answered; it is over when openMailbox returns. trusted callers need no PIN.
//
// On its own mailbox a phone also gets the new messages of its groups, because those
// switch its message light on too.
func (s *Server) openMailbox(ctx context.Context, in *diago.DialogServerSession, mailbox string, trusted bool) error {
	defer call.EndLeg(in, s.log)
	exists := s.hasMailbox(mailbox)
	var groups []string
	if trusted && mailbox == in.FromUser() {
		groups = s.groupMailboxesOf(mailbox)
	}
	if !exists && len(groups) == 0 {
		call.PlayPrompts(ctx, in, s.log, s.sounds("feature-not-avail-line.wav")...)
		return nil
	}
	if !trusted && !s.askPIN(ctx, in, mailbox) {
		return nil
	}
	s.log.Info("mailbox opened", "mailbox", mailbox, "from", in.FromUser())
	list, err := s.store.ListVoicemail(mailbox)
	if err != nil {
		s.log.Error("list voicemail", "mailbox", mailbox, "error", err)
		return err
	}
	var fresh, heard []store.VoicemailMessage
	for _, m := range list {
		if m.Heard {
			heard = append(heard, m)
		} else {
			fresh = append(fresh, m)
		}
	}
	for _, g := range groups {
		list, err := s.store.ListVoicemail(g)
		if err != nil {
			s.log.Error("list voicemail", "mailbox", g, "error", err)
		}
		for _, m := range list {
			if !m.Heard {
				fresh = append(fresh, m)
			}
		}
	}
	intro := s.sounds(mailboxSummary(len(fresh), len(heard))...)
	list = append(fresh, heard...)
	// A phone that is not in the group hears its messages but does not speak for it.
	mayGreet := exists && (!trusted || mailbox == in.FromUser() || slices.Contains(s.groupMailboxesOf(in.FromUser()), mailbox))
	more := s.playMessages(ctx, in, mailbox, list, intro)
	switch {
	case more && mayGreet:
		s.mailboxOptions(ctx, in, mailbox, len(list) == 0, intro)
	case len(list) == 0:
		call.PlayPrompts(ctx, in, s.log, intro...)
	}
	if ctx.Err() == nil {
		call.PlayPrompts(ctx, in, s.log, s.sounds("vm-goodbye.wav")...)
	}
	return nil
}

// mailboxSummary says how many messages there are.
func mailboxSummary(fresh, heard int) []string {
	word := func(n int) string {
		if n == 1 {
			return "vm-message.wav"
		}
		return "vm-messages.wav"
	}
	clips := []string{"vm-youhave.wav"}
	if fresh == 0 && heard == 0 {
		return append(clips, "vm-no.wav", "vm-messages.wav")
	}
	if fresh > 0 {
		clips = append(append(clips, countClips(fresh)...), "vm-INBOX.wav", word(fresh))
	}
	if fresh > 0 && heard > 0 {
		clips = append(clips, "vm-and.wav")
	}
	if heard > 0 {
		clips = append(append(clips, countClips(heard)...), "vm-Old.wav", word(heard))
	}
	return clips
}

func oneKey(string) bool { return true }

// playMessages plays messages one by one. It returns false if the caller has had
// enough.
func (s *Server) playMessages(ctx context.Context, in *diago.DialogServerSession, mailbox string, list []store.VoicemailMessage, intro []string) bool {
	if len(list) == 0 {
		return true
	}
	idle := 0
	for i := 0; i < len(list); {
		m := list[i]
		if ctx.Err() != nil {
			return false
		}
		from := s.sounds("vm-unknown-caller.wav")
		if s.extensions()[m.Caller] != nil {
			from = s.sounds(append([]string{"vm-from-extension.wav"}, digitClips(m.Caller)...)...)
		} else if clips := digitClips(m.Caller); len(clips) > 0 {
			from = s.sounds(append([]string{"vm-from-phonenumber.wav"}, clips...)...)
		}
		if m.Mailbox != mailbox { // "for 5 0 0"
			from = append(s.sounds(append([]string{"vm-for.wav"}, digitClips(m.Mailbox)...)...), from...)
		}
		if !m.Heard {
			if err := s.MarkVoicemail(m.ID, true); err != nil {
				s.log.Warn("voicemail", "error", err)
			}
			list[i].Heard = true
		}
		menu := []string{beepSound, "vm-repeat.wav"}
		if i > 0 {
			menu = append(menu, "vm-prev.wav")
		}
		menu = append(menu, "vm-next.wav", "vm-delete.wav")
		prompts := append(append(append(intro, from...), s.audio().Message(m.Mailbox, m.File)), s.sounds(menu...)...)
		intro = nil
		key := call.AskKeys(ctx, in, prompts, call.KeyOpts{First: 6 * time.Second, Done: oneKey, Once: true}, s.log)
		if key != "" {
			idle = 0
		}
		switch key {
		case "4":
			i = max(0, i-1)
		case "6":
			i++
		case "7":
			if err := s.DeleteVoicemail(m.ID); err != nil {
				s.log.Warn("voicemail", "error", err)
				call.PlayPrompts(ctx, in, s.log, s.sounds("an-error-has-occurred.wav")...)
				return false
			}
			list = append(list[:i:i], list[i+1:]...)
			intro = s.sounds("vm-deleted.wav")
		case "0":
			return true
		case "#":
			return false
		case "":
			if idle++; idle >= 2 {
				return false
			}
		}
	}
	call.PlayPrompts(ctx, in, s.log, append(intro, s.sounds("vm-nomore.wav")...)...)
	return true
}

// mailboxOptions offers to record the greeting.
func (s *Server) mailboxOptions(ctx context.Context, in *diago.DialogServerSession, mailbox string, empty bool, intro []string) {
	if !empty {
		intro = nil
	}
	prompts := append(intro, s.sounds("to-rerecord-announce.wav", "digits/0.wav")...)
	if call.AskKeys(ctx, in, prompts, call.KeyOpts{First: 6 * time.Second, Done: oneKey}, s.log) != "0" {
		return
	}
	for ctx.Err() == nil {
		call.PlayPrompts(ctx, in, s.log, s.sounds("vm-rec-unv.wav")...)
		if err := s.recordGreeting(ctx, in, s.audio().Greeting(mailbox)); err != nil {
			s.log.Info("greeting not recorded", "mailbox", mailbox, "error", err)
			call.PlayPrompts(ctx, in, s.log, s.sounds("vm-tooshort.wav")...)
			return
		}
		again := false
		for ctx.Err() == nil {
			key := call.AskKeys(ctx, in, s.sounds("vm-review.wav"), call.KeyOpts{First: 6 * time.Second, Done: oneKey}, s.log)
			if key == "2" {
				call.PlayPrompts(ctx, in, s.log, s.audio().Greeting(mailbox))
				continue
			}
			again = key == "3"
			break
		}
		if !again {
			call.PlayPrompts(ctx, in, s.log, s.sounds("vm-msgsaved.wav")...)
			return
		}
	}
}

var errTooShort = errors.New("nothing was recorded")

// recordGreeting replaces a greeting with what is said after the beep.
func (s *Server) recordGreeting(ctx context.Context, leg call.Leg, path string) error {
	if err := os.MkdirAll(dirOf(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	w, err := recording.Create(tmp)
	if err != nil {
		return err
	}
	call.RecordLeg(ctx, leg, w, s.soundPath(beepSound), maxGreeting, s.log)
	length, err := w.Close()
	if err == nil && length < minMessage {
		err = errTooShort
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		w.Discard()
		return err
	}
	s.log.Info("greeting recorded", "file", path, "length", length.Round(time.Second).String())
	return nil
}

// RecordGreeting rings a phone and records a greeting from it: a beep, the greeting,
// then # or hanging up. It returns once the phone rings.
func (s *Server) RecordGreeting(ext, path string) error {
	e := s.extensions()[ext]
	if e == nil || !e.Enabled || !s.reg.IsRegistered(ext) {
		return fmt.Errorf("the phone of extension %s is not registered", ext)
	}
	go func() {
		opts := s.connectOpts(ext, ext)
		opts.CallerName = "Record greeting"
		ctx, cancel := context.WithTimeout(context.Background(), call.RingTimeout(opts.RingTimeoutSeconds))
		defer cancel()
		leg, err := call.InviteExtension(ctx, s.inviteDialer(), s.reg, ext, opts, diago.InviteOptions{}, nil)
		if err != nil {
			s.log.Info("greeting not recorded", "extension", ext, "error", err)
			return
		}
		defer leg.Close()
		defer call.EndLeg(leg, s.log)
		legCtx := leg.Context()
		time.Sleep(600 * time.Millisecond) // the handset is on its way to the ear
		if err := s.recordGreeting(legCtx, leg, path); err != nil {
			s.log.Info("greeting not recorded", "extension", ext, "error", err)
			return
		}
		if legCtx.Err() == nil {
			call.PlayPrompts(legCtx, leg, s.log, path, s.soundPath("recorded.wav"))
		}
	}()
	return nil
}

// MarkVoicemail marks a message as heard or new and updates the phone's light.
func (s *Server) MarkVoicemail(id int64, heard bool) error {
	m, err := s.store.GetVoicemail(id)
	if err != nil || m == nil {
		return errors.Join(err, errNoMessage(m))
	}
	if err := s.store.SetVoicemailHeard(id, heard); err != nil {
		return err
	}
	s.notifyMailbox(m.Mailbox)
	return nil
}

// DeleteVoicemail deletes a message with its recording.
func (s *Server) DeleteVoicemail(id int64) error {
	m, err := s.store.GetVoicemail(id)
	if err != nil || m == nil {
		return errors.Join(err, errNoMessage(m))
	}
	if err := s.store.DeleteVoicemail(id); err != nil {
		return err
	}
	if err := os.Remove(s.audio().Message(m.Mailbox, m.File)); err != nil && !os.IsNotExist(err) {
		s.log.Warn("voicemail file not deleted", "error", err)
	}
	s.notifyMailbox(m.Mailbox)
	return nil
}

// ClearMailbox deletes everything in the mailbox of an extension or group that was deleted.
// Its number may be given to somebody else.
func (s *Server) ClearMailbox(ext string) error {
	list, err := s.store.ListVoicemail(ext)
	if err != nil {
		return err
	}
	for _, m := range list {
		if err := s.store.DeleteVoicemail(m.ID); err != nil {
			return err
		}
	}
	if !config.ValidExtension(ext) {
		return nil
	}
	return os.RemoveAll(s.audio().Mailbox(ext))
}

func errNoMessage(m *store.VoicemailMessage) error {
	if m == nil {
		return errors.New("that message no longer exists")
	}
	return nil
}

// mailboxCount is what the message light of an extension shows: its own messages and
// the new ones of its groups.
func (s *Server) mailboxCount(ext string) (fresh, heard int, ok bool) {
	fresh, heard, ok = s.ownMailboxCount(ext)
	for _, g := range s.groupMailboxesOf(ext) {
		n, _, err := s.store.CountVoicemail(g)
		if err != nil {
			continue
		}
		fresh, ok = fresh+n, true
	}
	return fresh, heard, ok
}

func (s *Server) ownMailboxCount(ext string) (fresh, heard int, ok bool) {
	if !s.hasMailbox(ext) {
		return 0, 0, false
	}
	fresh, heard, err := s.store.CountVoicemail(ext)
	return fresh, heard, err == nil
}
