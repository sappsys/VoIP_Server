package registrar

import (
	"time"

	"github.com/emiago/sipgo/sip"
)

// DialTarget returns the SIP URI, UDP/TCP destination (host:port), and transport for
// outbound INVITEs. A phone that restarted or changed address leaves its old binding
// behind until it expires, so the newest one that still answers is used.
func (r *Registrar) DialTarget(extension string) (sip.Uri, string, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := r.bindings[extension]
	now := time.Now()
	best := -1
	for i := len(list) - 1; i >= 0; i-- {
		if !list[i].Expires.After(now) {
			continue
		}
		if !list[i].unreachable() {
			best = i
			break
		}
		if best < 0 {
			best = i
		}
	}
	if best < 0 {
		r.log.Debug("contact lookup miss", "extension", extension)
		return sip.Uri{}, "", "", false
	}
	uri, dest, transport := bindingToDialTarget(extension, list[best])
	return uri, dest, transport, true
}

func (r *Registrar) ContactURI(extension string) (sip.Uri, bool) {
	uri, _, _, ok := r.DialTarget(extension)
	return uri, ok
}

func bindingToDialTarget(extension string, b Binding) (sip.Uri, string, string) {
	uri := *b.Contact.Address.Clone() // the parameters below must not leak into the binding
	if uri.User == "" {
		uri.User = extension
	}
	transport := ""
	if b.Contact.Params != nil {
		if uri.UriParams == nil {
			uri.UriParams = sip.NewParams()
		}
		if t, ok := b.Contact.Params.Get("transport"); ok && t != "" {
			uri.UriParams.Add("transport", t)
			transport = t
		}
	}
	if transport == "" && uri.UriParams != nil {
		if t, ok := uri.UriParams.Get("transport"); ok {
			transport = t
		}
	}
	dest := uri.HostPort()
	return uri, dest, transport
}
