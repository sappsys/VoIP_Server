package web

import (
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/dialrules"
	"github.com/sappsys/VoIP_Server/internal/guard"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// guard counts failed logins; nil without a PBX (tests), which blocks nobody.
func (s *Server) guard() *guard.Guard {
	if s.pbx == nil {
		return nil
	}
	return s.pbx.Guard()
}

func (s *Server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	o, err := s.store.Options()
	if err != nil {
		http.Error(w, "the settings cannot be read: "+err.Error(), http.StatusInternalServerError)
		return
	}
	blocked, _ := s.store.ListBlockedCallers()
	callers := emptyState("No callers are blocked.")
	if len(blocked) > 0 {
		var rows strings.Builder
		for _, b := range blocked {
			fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`, html.EscapeString(b.Number), html.EscapeString(b.Note),
				b.Since.Local().Format("2006-01-02 15:04"), actionForm("/security/unblock", "btn-secondary", "Unblock", "", "id", strconv.FormatInt(b.ID, 10)))
		}
		callers = dataTable(th("Number", "Note", "Since", ""), rows.String())
	}

	logins := emptyState("No addresses are blocked.")
	if list := s.guard().List(); len(list) > 0 {
		var rows strings.Builder
		for _, b := range list {
			what := "phones"
			if b.Service == guard.Web {
				what = "web pages"
			}
			fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%d</td><td>%s</td><td>%s</td></tr>`, html.EscapeString(b.Addr), what,
				html.EscapeString(b.Last), b.Tries, b.Until.Format("15:04:05"),
				actionForm("/security/login/unblock", "btn-secondary", "Unblock", "", "service", b.Service, "addr", b.Addr))
		}
		logins = dataTable(th("Address", "Blocked for", "Last name tried", "Attempts", "Until", ""), rows.String())
	}

	s.render(w, r, pageHeader("Security", "Who may not call, and who may not log in. Which numbers an extension may call is set on the <a href=\"/extensions\">Extensions</a> page.")+
		panel("Blocked callers", callers)+
		panel("Block a caller", formPost("/security/block",
			field("Number", `<input name="number" placeholder="01632 960123 or 0900*" required>`)+field("Note", `<input name="note" placeholder="Sales calls">`)+
				formActions(`<button type="submit">Block</button><span class="cell-detail">Calls from outside only. A * at the end blocks every number that starts like it.</span>`)))+
		panel("Withheld numbers", formPost("/security/withheld",
			checkbox("Refuse calls from outside without a number", "withheld", o.BlockWithheld)+
				formActions(`<button type="submit">Save</button><span class="cell-detail">Callers hear that calls without a number are not accepted.</span>`)))+
		panel("Blocked logins", logins)+
		panel("Login protection", formPost("/security/login",
			field("Block after failed logins (0 = never)", numberInput("failures", o.GuardFailures, 0, 1000))+
				field("Within (minutes)", numberInput("minutes", o.GuardMinutes, 1, 1440))+
				field("Block for (minutes)", numberInput("block_minutes", o.GuardBlockMinutes, 1, 43200))+
				field("Never block", fmt.Sprintf(`<input name="never" placeholder="192.168.1.0/24, 203.0.113.7"%s>`, valAttr(strings.Join(o.GuardNever, ", "))))+
				formActions(`<button type="submit">Save</button><span class="cell-detail">Counts wrong passwords of phones and of these pages, for each address. Trunks and phones that are registered are not blocked. A restart clears the list.</span>`))))
}

func (s *Server) handleCallerBlock(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	number := strings.TrimSpace(r.FormValue("number"))
	digits := dialrules.Normalize(strings.TrimSuffix(number, "*"), s.config().Security.CountryCode)
	var err error
	switch {
	case strings.Trim(strings.TrimSuffix(number, "*"), "+0123456789 ()-./") != "" || digits == "":
		err = errNotANumber
	case strings.HasSuffix(number, "*") && len(digits) < 2:
		err = errors.New("that would block nearly everybody; enter more digits")
	default:
		err = s.store.BlockCaller(number, strings.TrimSpace(r.FormValue("note")))
	}
	if err == nil && s.log != nil {
		s.log.Info("caller blocked", "number", number, "by", s.userName(r))
	}
	s.saved(w, r, err, backTo(r, "/security"))
}

func (s *Server) handleCallerUnblock(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.saved(w, r, s.store.UnblockCaller(formID(r)), "/security")
}

// updateOptions stores changed settings and makes the PBX use them.
func (s *Server) updateOptions(change func(*store.Options)) error {
	if err := s.store.UpdateOptions(change); err != nil {
		return err
	}
	if s.pbx != nil {
		return s.pbx.ApplyOptions()
	}
	return nil
}

func (s *Server) handleWithheld(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.saved(w, r, s.updateOptions(func(o *store.Options) { o.BlockWithheld = r.FormValue("withheld") == "1" }), "/security")
}

func (s *Server) handleLoginProtection(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	failures, err1 := numberField(r, "failures", "Failed logins", 0, 1000, 10)
	window, err2 := numberField(r, "minutes", "Within", 1, 1440, 10)
	block, err3 := numberField(r, "block_minutes", "Block for", 1, 43200, 60)
	never := splitCSV(r.FormValue("never"))
	err := errors.Join(err1, err2, err3)
	for _, n := range never {
		if _, _, cidrErr := net.ParseCIDR(n); cidrErr != nil && net.ParseIP(n) == nil {
			err = errors.Join(err, fmt.Errorf("%q is not an address or a network like 192.168.1.0/24", n))
		}
	}
	if err == nil {
		err = s.updateOptions(func(o *store.Options) {
			o.GuardFailures, o.GuardMinutes, o.GuardBlockMinutes, o.GuardNever = failures, window, block, never
		})
	}
	s.saved(w, r, err, "/security")
}

func (s *Server) handleLoginUnblock(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.guard().Forget(r.FormValue("service"), r.FormValue("addr"))
	s.saved(w, r, nil, "/security")
}

// loginBlocked refuses an address that has tried too many passwords.
func (s *Server) loginBlocked(w http.ResponseWriter, r *http.Request) bool {
	until, blocked := s.guard().Blocked(guard.Web, r.RemoteAddr)
	if !blocked {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(time.Until(until).Seconds())+1))
	http.Error(w, "Too many failed logins from your address. Try again after "+until.Format("15:04")+".", http.StatusTooManyRequests)
	return true
}

// alertBanner warns on every page about trunks that are down.
func (s *Server) alertBanner() string {
	if s.pbx == nil {
		return ""
	}
	var b strings.Builder
	for _, text := range s.pbx.TrunksDown() {
		b.WriteString(`<p class="error alert-banner" role="alert">` + html.EscapeString(text) + ` <a href="/trunks">Trunks</a></p>`)
	}
	return b.String()
}

// --- recording and alert settings, on the Settings page ---

func (s *Server) optionPanels() string {
	o, err := s.store.Options()
	if err != nil {
		return panel("Recording", `<p class="error">`+html.EscapeString(err.Error())+`</p>`)
	}
	code := s.config().Features.FeatureCodes().Record
	how := "Which calls are recorded is set for each extension."
	if code != "" {
		how += " During a call, " + code + " starts and stops a recording."
	}
	return panel("Call recording", `<p class="status-meta">`+html.EscapeString(how)+` In the UK, and in many other places, people have to be told that a call is recorded and why. Check the rules that apply to you.</p>`+
		formPost("/settings/recording",
			checkbox("Tell both parties before recording starts", "announce", o.AnnounceRecording)+
				field("Delete recordings after (days, 0 = never)", numberInput("days", o.RecordingDays, 0, 3650))+
				formActions(`<button type="submit">Save</button>`))) +
		panel("Trunk alerts", `<p class="status-meta">Sent when a trunk goes down and when it works again. These pages show a warning either way.</p>`+
			formPost("/settings/alerts",
				field("After (minutes down)", numberInput("after", o.AlertAfterMinutes, 0, 1440))+
					field("Message to extensions", fmt.Sprintf(`<input name="extensions" placeholder="101, 102"%s>`, valAttr(strings.Join(o.AlertExtensions, ", "))))+
					field("Webhook", fmt.Sprintf(`<input name="webhook" type="url" placeholder="http://homeassistant.local:8123/api/webhook/…"%s>`, valAttr(o.AlertWebhook)))+
					formActions(`<button type="submit">Save</button><button type="submit" class="btn-secondary" formaction="/settings/alerts/test">Send a test</button><span class="cell-detail">The test uses the saved settings. The webhook gets a JSON POST. The phones need text messages (SIP MESSAGE).</span>`)))
}

func (s *Server) handleRecordingSettings(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	days, err := numberField(r, "days", "Days", 0, 3650, 90)
	if err == nil {
		err = s.updateOptions(func(o *store.Options) { o.AnnounceRecording, o.RecordingDays = r.FormValue("announce") == "1", days })
	}
	s.saved(w, r, err, "/settings")
}

func (s *Server) handleAlertSettings(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	after, err := numberField(r, "after", "Minutes", 0, 1440, 2)
	hook := strings.TrimSpace(r.FormValue("webhook"))
	if u, perr := url.Parse(hook); hook != "" && (perr != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "") {
		err = errors.Join(err, errors.New("the webhook must be an http or https address"))
	}
	list := splitCSV(r.FormValue("extensions"))
	exts, _ := s.loadExtensions()
	for _, n := range list {
		if exts[n] == nil {
			err = errors.Join(err, fmt.Errorf("there is no extension %s", n))
		}
	}
	if err == nil {
		err = s.updateOptions(func(o *store.Options) { o.AlertAfterMinutes, o.AlertWebhook, o.AlertExtensions = after, hook, list })
	}
	s.saved(w, r, err, "/settings")
}

func (s *Server) handleAlertTest(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	err := errNoPBX
	if s.pbx != nil {
		err = s.pbx.TestAlert()
	}
	if err != nil {
		http.Error(w, "The test alert was not delivered: "+err.Error(), http.StatusBadGateway)
		return
	}
	redirectTo(w, r, "/settings")
}
