package registrar

import (
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// BindingStore keeps registrations over a restart.
type BindingStore interface {
	SaveRegistrations([]store.Registration) error
	LoadRegistrations() ([]store.Registration, error)
}

// SetStore restores the registrations that have not expired, and saves them from now
// on. Call it before the server starts.
func (r *Registrar) SetStore(st BindingStore) {
	r.store = st
	saved, err := st.LoadRegistrations()
	if err != nil {
		r.log.Warn("load registrations", "error", err)
		return
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range saved {
		ext := r.exts[s.Extension]
		var uri sip.Uri
		if ext == nil || !ext.Enabled || !s.Expires.After(now) || sip.ParseUri(s.Contact, &uri) != nil {
			continue
		}
		r.bindings[s.Extension] = append(r.bindings[s.Extension], Binding{
			Contact: sip.ContactHeader{Address: uri},
			Expires: s.Expires,
			granted: s.Granted,
			source:  s.Source,
		})
		r.log.Info("registration restored", "user", s.Extension, "contact", s.Contact, "source", s.Source)
	}
}

// save stores all registrations. Keepalives extend them in memory only, so the expiry
// GC calls this every minute too.
func (r *Registrar) save() {
	if r.store == nil {
		return
	}
	r.saveMu.Lock() // snapshot and write together, or an older one could win
	defer r.saveMu.Unlock()
	var list []store.Registration
	for ext, bindings := range r.snapshotBindings() {
		for _, b := range bindings {
			list = append(list, store.Registration{
				Extension: ext,
				Contact:   b.Contact.Address.String(),
				Source:    b.source,
				Expires:   b.Expires,
				Granted:   b.granted,
			})
		}
	}
	if err := r.store.SaveRegistrations(list); err != nil {
		r.log.Warn("save registrations", "error", err)
	}
}

// beginBackground counts work a REGISTER started, unless the registrar was closed.
func (r *Registrar) beginBackground() bool {
	r.bgMu.Lock()
	defer r.bgMu.Unlock()
	if r.closed {
		return false
	}
	r.bg.Add(1)
	return true
}

// Close waits for the work REGISTERs started (saving bindings, delivering stored
// messages), then saves the bindings a last time. Call it before closing the store.
func (r *Registrar) Close() {
	r.bgMu.Lock()
	if r.closed {
		r.bgMu.Unlock()
		return
	}
	r.closed = true
	r.bgMu.Unlock()
	r.bg.Wait()
	r.save()
}
