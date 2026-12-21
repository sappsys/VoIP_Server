package registrar

import (
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
)

// SenderAuthorized reports whether extension is registered and the packet source
// matches a live binding (prevents spoofed From on MESSAGE).
func (r *Registrar) SenderAuthorized(extension, source string) bool {
	if extension == "" || source == "" {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := r.bindings[extension]
	now := time.Now()
	for _, b := range list {
		if !b.Expires.After(now) {
			continue
		}
		_, dest, _ := bindingToDialTarget(extension, b)
		if destinationsMatch(dest, source) || (b.source != "" && destinationsMatch(b.source, source)) {
			return true
		}
	}
	return false
}

// Trusted reports whether a request for extension comes from the host the extension
// is registered from. Unlike SenderAuthorized it ignores the port, which differs
// for every TCP connection and for phones that send calls from another socket.
func (r *Registrar) Trusted(extension, source string) bool {
	host, _ := parseHostPort(source)
	if extension == "" || host == "" {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := time.Now()
	for _, b := range r.bindings[extension] {
		if !b.Expires.After(now) {
			continue
		}
		bound, _ := parseHostPort(b.source)
		if bound == "" {
			bound = b.Contact.Address.Host
		}
		if strings.EqualFold(bound, host) {
			return true
		}
	}
	return false
}

// Authenticate checks the digest credentials of any request against the password of
// extension. If they are missing or wrong it returns the response to send.
func (r *Registrar) Authenticate(req *sip.Request, extension string) (ok bool, res *sip.Response) {
	r.mu.RLock()
	ext := r.exts[extension]
	r.mu.RUnlock()
	if ext == nil || !ext.Enabled {
		return false, sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil)
	}
	d := r.digest.authorize(req, r.realm, extension, ext.Password)
	if d.wrongPassword {
		r.authFailed(req.Source(), extension)
	}
	return d.outcome == authOK, d.res
}

func destinationsMatch(a, b string) bool {
	return strings.EqualFold(normalizeDest(a), normalizeDest(b))
}

func normalizeDest(dest string) string {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return ""
	}
	if !strings.Contains(dest, ":") {
		return dest + ":5060"
	}
	return dest
}
