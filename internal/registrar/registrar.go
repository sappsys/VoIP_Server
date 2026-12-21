package registrar

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

type Binding struct {
	Contact sip.ContactHeader
	Expires time.Time
	// granted is the server-accepted registration lifetime (used to refresh on OPTIONS).
	granted time.Duration
	// source is the address the REGISTER came from.
	source string
	// missed counts consecutive unanswered keepalives.
	missed int
	// userAgent is the phone's User-Agent header; since is when this contact
	// first registered (kept across refreshes). Neither survives a restart.
	userAgent string
	since     time.Time
}

// unreachable reports that the phone has stopped answering, typically because it
// moved to another address and registered again from there.
func (b Binding) unreachable() bool { return b.missed >= 2 }

type Registrar struct {
	realm               string
	exts                map[string]*config.Extension
	digest              *registerDigestAuth
	mu                  sync.RWMutex
	bindings            map[string][]Binding
	log                 *slog.Logger
	minExpiry           time.Duration
	maxExpiry           time.Duration
	preserveContactHost bool
	optionsKeepalive    time.Duration
	onBindingChange     func(extension string)
	onRefresh           func(extension string)
	onAuthFailure       func(source, user string)
	blocked             func(source string) bool
	store               BindingStore
	saveMu              sync.Mutex
	bgMu                sync.Mutex     // guards closed and bg.Add
	bg                  sync.WaitGroup // REGISTER follow-ups still running
	closed              bool
}

func New(realm string, srv config.ServerConfig, exts map[string]*config.Extension, log *slog.Logger) *Registrar {
	if log == nil {
		log = slog.Default()
	}
	minExpiry := time.Duration(srv.RegisterMinExpiry) * time.Second
	if srv.RegisterMinExpiry <= 0 {
		minExpiry = 60 * time.Second
	}
	maxExpiry := time.Duration(srv.RegisterMaxExpiry) * time.Second
	if srv.RegisterMaxExpiry <= 0 {
		maxExpiry = 3600 * time.Second
	}
	keepalive := time.Duration(srv.OptionsKeepaliveSeconds) * time.Second
	if srv.OptionsKeepaliveSeconds == 0 { // negative disables keepalives
		keepalive = 30 * time.Second
	}
	return &Registrar{
		realm:               realm,
		exts:                exts,
		digest:              newRegisterDigestAuth(maxExpiry, log),
		bindings:            make(map[string][]Binding),
		log:                 log,
		minExpiry:           minExpiry,
		maxExpiry:           maxExpiry,
		preserveContactHost: srv.PreserveContactHost,
		optionsKeepalive:    keepalive,
	}
}

func (r *Registrar) UpdateExtensions(exts map[string]*config.Extension) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.exts = exts
}

func (r *Registrar) Attach(server *sipgo.Server) {
	server.OnRegister(Guard(r.log, r.handleRegister))
	server.OnOptions(Guard(r.log, r.handleOptions))
}

// Guard keeps a malformed request from taking the whole PBX down with it.
func Guard(log *slog.Logger, h sipgo.RequestHandler) sipgo.RequestHandler {
	return func(req *sip.Request, tx sip.ServerTransaction) {
		defer func() {
			p := recover()
			if p == nil {
				return
			}
			log.Error("recovered from panic in SIP handler", "method", req.Method, "source", req.Source(),
				"panic", p, "stack", string(debug.Stack()))
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusInternalServerError, "Internal Server Error", nil))
		}()
		h(req, tx)
	}
}

// SetOnBindingChange registers fn to run when an extension gains, moves or loses
// its registration. Set callbacks before the server starts.
func (r *Registrar) SetOnBindingChange(fn func(extension string)) {
	r.onBindingChange = fn
}

// SetOnRefresh registers fn to run after every successful REGISTER.
func (r *Registrar) SetOnRefresh(fn func(extension string)) {
	r.onRefresh = fn
}

// SetGuard registers failed to run after a login with a wrong name or password, and
// blocked to tell whether an address may log in at all.
func (r *Registrar) SetGuard(failed func(source, user string), blocked func(source string) bool) {
	r.onAuthFailure, r.blocked = failed, blocked
}

// Refused reports whether requests of an extension from source are refused because
// the address is blocked. A phone that is registered there is still let through: it
// may share the address with the culprit.
func (r *Registrar) Refused(extension, source string) bool {
	return r.blocked != nil && r.blocked(source) && !r.Trusted(extension, source)
}

func (r *Registrar) authFailed(source, user string) {
	if r.onAuthFailure != nil {
		r.onAuthFailure(source, user)
	}
}

// RunBackground starts registration maintenance (OPTIONS keepalive and expiry GC).
func (r *Registrar) RunBackground(ctx context.Context, client *sipgo.Client) {
	if client != nil && r.optionsKeepalive > 0 {
		go r.runOptionsKeepalive(ctx, client)
	}
	go r.runExpiryGC(ctx)
}

func (r *Registrar) handleRegister(req *sip.Request, tx sip.ServerTransaction) {
	user := extractRegisterUser(req)
	source := req.Source()
	r.log.Debug("register request", "user", user, "source", source)

	if r.Refused(user, source) {
		r.log.Debug("register refused: address is blocked", "user", user, "source", source)
		r.authFailed(source, user)
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil))
		return
	}

	r.mu.RLock()
	ext, ok := r.exts[user]
	r.mu.RUnlock()
	if !ok || !ext.Enabled {
		if !ok {
			r.authFailed(source, user)
		}
		r.log.Debug("register rejected", "user", user, "reason", "unknown_or_disabled")
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusNotFound, "Not Found", nil))
		return
	}

	decision := r.digest.authorize(req, r.realm, user, ext.Password)
	switch decision.outcome {
	case authOK:
		// continue below
	case authChallenge:
		if decision.wrongPassword {
			r.authFailed(source, user)
		}
		r.log.Debug("register digest challenge", "user", user, "source", source, "reason", decision.reason)
		if decision.res != nil {
			_ = tx.Respond(decision.res)
		}
		return
	default:
		r.log.Info("register auth denied", "user", user, "source", source, "reason", decision.reason)
		if decision.res != nil {
			_ = tx.Respond(decision.res)
		}
		return
	}

	expiry := r.parseRequestedExpiry(req)
	contact := req.Contact()
	if contact == nil {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusBadRequest, "Bad Request", nil))
		return
	}

	var stored sip.ContactHeader
	grantedSec := 0
	changed := false

	if expiry == 0 || isWildcardContact(*contact) {
		changed = r.removeBinding(user, *contact, source)
		r.log.Info("register removed", "user", user, "contact", contact.Address.String(), "source", source)
	} else {
		if expiry < r.minExpiry {
			r.log.Debug("register expiry too short", "user", user, "requested", expiry, "min", r.minExpiry)
			res := sip.NewResponseFromRequest(req, sip.StatusIntervalToBrief, "Interval Too Brief", nil)
			min := sip.NewHeader("Min-Expires", strconv.Itoa(int(r.minExpiry.Seconds())))
			res.AppendHeader(min)
			_ = tx.Respond(res)
			return
		}
		if expiry > r.maxExpiry {
			expiry = r.maxExpiry
		}
		if expiry <= 0 {
			expiry = r.minExpiry
		}
		stored = rewriteContactForNAT(*contact.Clone(), source, r.preserveContactHost)
		grantedSec = int(expiry.Seconds())
		ua := ""
		if h := req.GetHeader("User-Agent"); h != nil {
			ua = h.Value()
		}
		changed = r.addBinding(user, source, Binding{
			Contact:   stored,
			Expires:   time.Now().Add(expiry),
			granted:   expiry,
			source:    source,
			userAgent: ua,
		})
		r.log.Info("register ok", "user", user, "contact", stored.Address.String(), "expires_sec", grantedSec, "source", source)
	}

	// Answer first: the callbacks send requests to the phone, which must not delay
	// or overtake its 200 OK.
	_ = tx.Respond(buildRegisterOK(req, stored, grantedSec))
	if !r.beginBackground() {
		return // shutting down
	}
	go func() {
		defer r.bg.Done()
		if changed {
			r.save()
			r.fireBindingChange(user)
		}
		if grantedSec > 0 && r.onRefresh != nil {
			r.onRefresh(user)
		}
	}()
}

func (r *Registrar) handleOptions(req *sip.Request, tx sip.ServerTransaction) {
	user := ""
	if req.From() != nil {
		user = req.From().Address.User
	}
	if user == "" {
		user = extractRegisterUser(req)
	}
	source := req.Source()
	r.log.Debug("options request", "user", user, "source", source)
	if user != "" {
		if contact := req.Contact(); contact != nil {
			r.touchBinding(user, *contact, source)
		} else {
			r.touchBindingBySource(user, source)
		}
	}
	res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
	allow := sip.NewHeader("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, REGISTER, REFER, NOTIFY, INFO, UPDATE, MESSAGE, SUBSCRIBE")
	allowEvents := sip.NewHeader("Allow-Events", "presence, message-summary")
	res.AppendHeader(allow)
	res.AppendHeader(allowEvents)
	_ = tx.Respond(res)
}

func (r *Registrar) parseRequestedExpiry(req *sip.Request) time.Duration {
	expiry := 3600 * time.Second
	if h := req.GetHeader("Expires"); h != nil {
		if sec, err := strconv.Atoi(h.Value()); err == nil && sec >= 0 {
			expiry = time.Duration(sec) * time.Second
		}
	}
	// The Contact parameter takes precedence (RFC 3261 10.2.1.1).
	if contact := req.Contact(); contact != nil && contact.Params != nil {
		if v, ok := contact.Params.Get("expires"); ok {
			if sec, err := strconv.Atoi(v); err == nil && sec >= 0 {
				expiry = time.Duration(sec) * time.Second
			}
		}
	}
	return expiry
}

// addBinding stores b as the latest binding of user. It reports whether that
// changed anything, i.e. it was not a refresh.
func (r *Registrar) addBinding(user, source string, b Binding) (changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed = true
	now := time.Now()
	dest, _ := bindingDestFromContact(user, b.Contact)
	list := r.bindings[user]
	out := make([]Binding, 0, len(list)+1)
	for _, existing := range list {
		if contactKey(existing.Contact.Address) == contactKey(b.Contact.Address) && existing.Expires.After(now) {
			if !existing.unreachable() {
				changed = false
			}
			if b.since.IsZero() {
				b.since = existing.since // a refresh, not a new registration
			}
		}
		if contactMatchesStored(user, existing.Contact, b.Contact, source, r.preserveContactHost) {
			continue
		}
		existingDest, ok := bindingDestFromContact(user, existing.Contact)
		if ok && dest != "" && destinationsMatch(existingDest, dest) {
			continue
		}
		out = append(out, existing)
	}
	if b.since.IsZero() {
		b.since = now
	}
	r.bindings[user] = append(out, b)
	return changed
}

func (r *Registrar) removeBinding(user string, contact sip.ContactHeader, source string) (changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.bindings[user]
	if isWildcardContact(contact) {
		delete(r.bindings, user)
		return len(list) > 0
	}
	out := make([]Binding, 0, len(list)) // snapshots share the old array
	for _, b := range list {
		if contactMatchesStored(user, b.Contact, contact, source, r.preserveContactHost) {
			continue
		}
		out = append(out, b)
	}
	if len(out) == 0 {
		delete(r.bindings, user)
	} else {
		r.bindings[user] = out
	}
	return len(out) != len(list)
}

func (r *Registrar) fireBindingChange(user string) {
	if r.onBindingChange != nil {
		r.onBindingChange(user)
	}
}

func (r *Registrar) touchBinding(user string, contact sip.ContactHeader, source string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.bindings[user]
	if len(list) == 0 {
		return
	}
	for i, b := range list {
		if !contactMatchesStored(user, b.Contact, contact, source, r.preserveContactHost) {
			continue
		}
		refresh := b.granted
		if refresh <= 0 {
			refresh = r.maxExpiry
		}
		list[i].Expires = time.Now().Add(refresh)
		list[i].missed = 0
		if !r.preserveContactHost && source != "" {
			list[i].Contact = rewriteContactForNAT(contact, source, false)
		}
		r.bindings[user] = list
		r.log.Debug("register refreshed via options", "user", user, "source", source, "expires_sec", int(refresh.Seconds()))
		return
	}
}

func (r *Registrar) touchBindingBySource(user, source string) {
	if source == "" {
		r.touchBindingByUser(user)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.bindings[user]
	for i, b := range list {
		dest, ok := bindingDestFromContact(user, b.Contact)
		if !ok || !destinationsMatch(dest, source) {
			continue
		}
		refresh := b.granted
		if refresh <= 0 {
			refresh = r.maxExpiry
		}
		list[i].Expires = time.Now().Add(refresh)
		r.bindings[user] = list
		r.log.Debug("register refreshed via options", "user", user, "source", source, "expires_sec", int(refresh.Seconds()))
		return
	}
}

func (r *Registrar) touchBindingByUser(user string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.bindings[user]
	for i := range list {
		refresh := list[i].granted
		if refresh <= 0 {
			refresh = r.maxExpiry
		}
		list[i].Expires = time.Now().Add(refresh)
	}
	if len(list) > 0 {
		r.bindings[user] = list
		r.log.Debug("register refreshed via options", "user", user, "bindings", len(list))
	}
}

func (r *Registrar) IsRegistered(extension string) bool {
	_, ok := r.ContactURI(extension)
	return ok
}

func (r *Registrar) RegisteredExtensions() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.registeredExtensionsLocked(time.Now())
}

// RegisterForTest seeds a contact binding without a SIP REGISTER (tests only).
func (r *Registrar) RegisterForTest(ext string, uri sip.Uri) {
	r.addBinding(ext, "", Binding{
		Contact: sip.ContactHeader{Address: uri},
		Expires: time.Now().Add(24 * time.Hour),
		granted: 24 * time.Hour,
	})
	r.fireBindingChange(ext)
}

func (r *Registrar) registeredExtensionsLocked(now time.Time) []string {
	var out []string
	for ext, list := range r.bindings {
		for _, b := range list {
			if b.Expires.After(now) {
				out = append(out, ext)
				break
			}
		}
	}
	return out
}

func (r *Registrar) runExpiryGC(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			removed := r.pruneExpired()
			if removed > 0 {
				r.log.Debug("registration gc", "removed_bindings", removed)
			}
			if r.beginBackground() {
				r.save()
				r.bg.Done()
			}
		}
	}
}

func (r *Registrar) pruneExpired() int {
	r.mu.Lock()
	now := time.Now()
	removed := 0
	changed := make(map[string]struct{})
	for user, list := range r.bindings {
		out := make([]Binding, 0, len(list))
		for _, b := range list {
			if b.Expires.After(now) {
				out = append(out, b)
			} else {
				removed++
				changed[user] = struct{}{}
				r.log.Debug("registration expired", "user", user, "contact", b.Contact.Address.String())
			}
		}
		if len(out) == 0 {
			delete(r.bindings, user)
		} else {
			r.bindings[user] = out
		}
	}
	r.mu.Unlock()
	for user := range changed {
		r.fireBindingChange(user)
	}
	return removed
}

func (r *Registrar) runOptionsKeepalive(ctx context.Context, client *sipgo.Client) {
	ticker := time.NewTicker(r.optionsKeepalive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.sendOptionsKeepalive(ctx, client)
		}
	}
}

const (
	keepaliveTimeout  = 5 * time.Second
	keepaliveParallel = 16
)

// sendOptionsKeepalive pings every binding. Phones are pinged in parallel: one that
// is switched off must not delay the NAT refresh of all others by its timeout.
func (r *Registrar) sendOptionsKeepalive(ctx context.Context, client *sipgo.Client) {
	snapshot := r.snapshotBindings()
	if len(snapshot) == 0 {
		return
	}
	r.log.Debug("options keepalive cycle", "bindings", len(snapshot))
	var wg sync.WaitGroup
	slots := make(chan struct{}, keepaliveParallel)
	for ext, list := range snapshot {
		for _, b := range list {
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				r.pingBinding(ctx, client, ext, b)
			}()
		}
	}
	wg.Wait()
}

func (r *Registrar) pingBinding(ctx context.Context, client *sipgo.Client, ext string, b Binding) {
	uri, dest, transport := bindingToDialTarget(ext, b)
	req := sip.NewRequest(sip.OPTIONS, uri)
	req.SetDestination(dest)
	if transport != "" {
		req.SetTransport(strings.ToUpper(transport))
	}
	pingCtx, cancel := context.WithTimeout(ctx, keepaliveTimeout)
	defer cancel()
	res, err := diago.ClientDo(pingCtx, client, req)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		r.log.Debug("options keepalive failed", "extension", ext, "uri", uri.String(), "error", err)
		r.missKeepalive(ext, b)
		return
	}
	// Any answer proves the phone is there, but only 2xx extends the registration.
	if res.IsSuccess() {
		r.touchBinding(ext, b.Contact, dest)
	}
	r.log.Debug("options keepalive answered", "extension", ext, "uri", uri.String(), "status", res.StatusCode)
}

func (r *Registrar) missKeepalive(ext string, b Binding) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, cur := range r.bindings[ext] {
		if contactKey(cur.Contact.Address) == contactKey(b.Contact.Address) {
			r.bindings[ext][i].missed++
		}
	}
}

func (r *Registrar) snapshotBindings() map[string][]Binding {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := time.Now()
	out := make(map[string][]Binding, len(r.bindings))
	for ext, list := range r.bindings {
		var live []Binding
		for _, b := range list {
			if b.Expires.After(now) {
				live = append(live, b)
			}
		}
		if len(live) > 0 {
			out[ext] = live
		}
	}
	return out
}

// Registration describes one live binding of an extension, for status pages.
type Registration struct {
	Extension   string
	Contact     string // where calls to the phone are sent
	Source      string // address the REGISTER came from
	Transport   string
	UserAgent   string    // empty until the phone registers after a restart
	Since       time.Time // zero if registered before the last restart
	Expires     time.Time
	Unreachable bool // has stopped answering keepalives
}

// Registrations returns the unexpired bindings, by extension and then age.
func (r *Registrar) Registrations() []Registration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := time.Now()
	var out []Registration
	for ext, list := range r.bindings {
		for _, b := range list {
			if !b.Expires.After(now) {
				continue
			}
			uri, _, transport := bindingToDialTarget(ext, b)
			if transport == "" {
				transport = "udp"
			}
			out = append(out, Registration{
				Extension:   ext,
				Contact:     uri.HostPort(),
				Source:      b.source,
				Transport:   strings.ToUpper(transport),
				UserAgent:   b.userAgent,
				Since:       b.since,
				Expires:     b.Expires,
				Unreachable: b.unreachable(),
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Extension != out[j].Extension {
			return out[i].Extension < out[j].Extension
		}
		return out[i].Since.Before(out[j].Since)
	})
	return out
}
