package presence

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
)

// Message waiting indication (RFC 3842): the voicemail light of a phone.
const (
	eventMWI       = "message-summary"
	mwiContentType = "application/simple-message-summary"
)

// MailboxCounter returns the new and heard messages of an extension. ok is false if
// it has no mailbox.
type MailboxCounter func(ext string) (fresh, heard int, ok bool)

// SetMailbox sets where message counts come from and the number that opens a mailbox.
func (h *Handler) SetMailbox(count MailboxCounter, number string) {
	h.mu.Lock()
	h.mailbox, h.account = count, number
	h.mu.Unlock()
}

func (h *Handler) mailboxCount(ext string) (fresh, heard int, account string, ok bool) {
	h.mu.RLock()
	count, account := h.mailbox, h.account
	h.mu.RUnlock()
	if count == nil {
		return 0, 0, "", false
	}
	fresh, heard, ok = count(ext)
	return fresh, heard, account, ok
}

func (h *Handler) mwiBody(ext string) []byte {
	fresh, heard, account, _ := h.mailboxCount(ext)
	waiting := "no"
	if fresh > 0 {
		waiting = "yes"
	}
	if account == "" {
		account = ext
	}
	return fmt.Appendf(nil, "Messages-Waiting: %s\r\nMessage-Account: sip:%s@%s\r\nVoice-Message: %d/%d (0/0)\r\n",
		waiting, account, h.domain, fresh, heard)
}

// NotifyMailbox updates the message light of an extension's phone. Phones that have
// not asked for it are told anyway: many expect that.
func (h *Handler) NotifyMailbox(ext string) {
	subscribed := false
	for _, sub := range h.subs.ForWatched(ext) {
		if sub.Event == eventMWI {
			subscribed = true
			go h.notifySubscription(sub, "active")
		}
	}
	if !subscribed {
		go h.pushMailbox(ext)
	}
}

func (h *Handler) pushMailbox(ext string) {
	uri, dest, transport, ok := h.reg.DialTarget(ext)
	if !ok || h.client == nil {
		return
	}
	req := sip.NewRequest(sip.NOTIFY, uri)
	req.SetDestination(dest)
	if transport != "" {
		req.SetTransport(strings.ToUpper(transport))
	}
	from := &sip.FromHeader{Address: sip.Uri{Scheme: "sip", User: ext, Host: h.domain}, Params: sip.NewParams()}
	from.Params.Add("tag", sip.GenerateTagN(16))
	req.AppendHeader(from)
	req.AppendHeader(&sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: ext, Host: h.domain}, Params: sip.NewParams()})
	req.AppendHeader(h.contact(ext))
	req.AppendHeader(sip.NewHeader("Event", eventMWI))
	req.AppendHeader(sip.NewHeader("Subscription-State", "active"))
	req.AppendHeader(sip.NewHeader("Content-Type", mwiContentType))
	req.SetBody(h.mwiBody(ext))
	ctx, cancel := context.WithTimeout(context.Background(), notifyTimeout)
	defer cancel()
	res, err := diago.ClientDo(ctx, h.client, req)
	if err != nil {
		h.log.Debug("message light not updated", "extension", ext, "error", err)
		return
	}
	h.log.Debug("message light updated", "extension", ext, "status", res.StatusCode)
}

// mwiRepeat is how often a phone that registers again is told about messages it was
// told about already. A phone that restarted keeps its address, so nothing else shows
// that its light is off.
const mwiRepeat = 10 * time.Minute

// OnRegistered updates the message light of a phone that has just registered.
func (h *Handler) OnRegistered(ext string) {
	fresh, _, _, ok := h.mailboxCount(ext)
	if !ok || fresh == 0 {
		return
	}
	h.mu.Lock()
	last := h.lightAt[ext]
	due := time.Since(last) >= mwiRepeat
	if due {
		if h.lightAt == nil {
			h.lightAt = map[string]time.Time{}
		}
		h.lightAt[ext] = time.Now()
	}
	h.mu.Unlock()
	if due {
		h.NotifyMailbox(ext)
	}
}
