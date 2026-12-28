package web

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/pbx"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/trunk"
)

func (s *Server) handleTrunks(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	admin := s.isAdmin(r)
	var editing *config.TrunkConfig
	if id, err := strconv.Atoi(r.URL.Query().Get("edit")); err == nil {
		if t, ok := cfg.TrunkByIDAny(id); ok && t.Editable() {
			editing = &t
		}
	}

	var rows string
	for _, t := range cfg.Trunks {
		actions := ""
		if admin {
			actions = "<td></td>" // config.toml trunks are changed in the file
		}
		if t.Editable() && admin {
			actions = "<td>" + rowActions(
				editLink(fmt.Sprintf("/trunks?edit=%d", t.ID)),
				deleteForm("/trunks/delete", "id", strconv.Itoa(t.ID)),
			) + "</td>"
		}
		rows += fmt.Sprintf(`<tr><td>%d</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td class="cell-detail">%s</td>%s</tr>`,
			t.ID, html.EscapeString(t.Name), html.EscapeString(t.Prefix), html.EscapeString(t.Server),
			html.EscapeString(strings.ToUpper(t.Transport)), yesNo(t.Registers()), html.EscapeString(keepaliveLabel(t)), yesNo(t.Enabled),
			html.EscapeString(t.SourceLabel()), actions)
	}
	table := emptyState("No trunks yet.")
	if rows != "" {
		headers := th("ID", "Name", "Prefix", "Server", "Transport", "Registers", "Keepalive", "Enabled", "Defined in")
		if admin {
			headers += th("Actions")
		}
		table = dataTable(headers, rows)
	}
	content := pageHeader("Trunks", "Trunks added here are stored in the trunks directory; trunks in <code>config.toml</code> are shown but changed only there. Where each trunk's calls go is set under Inbound routing.") +
		panel("Trunks", table) +
		s.routingPanel(r, cfg, admin) +
		adminOnly(admin, trunkForm(cfg, editing)+s.emergencyPanel(cfg))
	s.render(w, r, content)
}

// routingAnchor is where the form of the routing panel is.
const routingAnchor = "routing-form"

// Choices of a rule that are not numbers.
const (
	routeAllLabel      = "All extensions"
	noAnswerBusyLabel  = "Busy tone"
	closedAsOpenLabel  = "Same as when open"
	closedNoAnswerText = "No answer"
)

// routingPanel lists the inbound routing rules, one per trunk, and the form that adds
// or changes one. A trunk without a rule rings every extension.
func (s *Server) routingPanel(r *http.Request, cfg *config.Config, admin bool) string {
	routes, _ := s.store.ListTrunkRoutes()
	ruleOf := map[int]store.TrunkRoute{}
	for _, rt := range routes {
		ruleOf[rt.TrunkID] = rt
	}
	numbers := s.destinations()
	show := func(number, def string) string {
		switch number {
		case "":
			return def
		case store.ClosedNoAnswer:
			return closedNoAnswerText
		}
		return numbers.label(number)
	}
	var rows string
	for _, t := range cfg.Trunks {
		rt, ok := ruleOf[t.ID]
		if !ok {
			continue
		}
		target := rt.RouteTarget
		if rt.RouteType == "all" {
			target = ""
		}
		actions := ""
		if admin {
			actions = "<td>" + rowActions(
				fmt.Sprintf(`<a class="btn-secondary btn-sm" href="/trunks?rule=%d#%s">Edit</a>`, t.ID, routingAnchor),
				deleteForm("/trunks/route/delete", "trunk_id", strconv.Itoa(t.ID)),
			) + "</td>"
		}
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td>%s</tr>`,
			html.EscapeString(ruleTrunkLabel(t)), html.EscapeString(show(target, routeAllLabel)),
			html.EscapeString(show(rt.NoAnswer, noAnswerBusyLabel)), html.EscapeString(show(rt.Closed, closedAsOpenLabel)), actions)
	}
	table := emptyState("No rules yet: every trunk rings all extensions, with busy tone if nobody answers.")
	if rows != "" {
		headers := th("Trunk", "Calls ring", "If nobody answers (when open)", "When closed")
		if admin {
			headers += th("Actions")
		}
		table = dataTable(headers, rows) + `<p class="cell-detail">A trunk without a rule rings all extensions, with busy tone if nobody answers.</p>`
	}
	if !admin || len(cfg.Trunks) == 0 {
		return panel("Inbound routing", table)
	}

	// The form: a trunk that has no rule yet, or the one being changed.
	var editing *store.TrunkRoute
	if id, err := strconv.Atoi(r.URL.Query().Get("rule")); err == nil {
		if rt, ok := ruleOf[id]; ok {
			editing = &rt
		}
	}
	rule := store.TrunkRoute{}
	if editing != nil {
		rule = *editing
		if rule.RouteType == "all" {
			rule.RouteTarget = ""
		}
	}
	var trunks string
	for _, t := range cfg.Trunks {
		if _, taken := ruleOf[t.ID]; taken && (editing == nil || t.ID != editing.TrunkID) {
			continue
		}
		trunks += fmt.Sprintf(`<option value="%d"%s>%s</option>`, t.ID, selectedAttr(editing != nil && t.ID == editing.TrunkID), html.EscapeString(ruleTrunkLabel(t)))
	}
	title := "Add rule"
	if editing != nil {
		title = "Edit rule"
	}
	var form string
	if trunks == "" {
		form = `<p class="cell-detail">Every trunk has a rule: change one with its Edit button.</p>`
	} else {
		hidden := ""
		if editing != nil {
			hidden = hiddenField("old_trunk_id", strconv.Itoa(editing.TrunkID))
		}
		form = formPost("/trunks/route", hidden+
			field("Trunk", `<select name="trunk_id" required>`+trunks+`</select>`)+
			numbers.field("Calls ring", "route_target", rule.RouteTarget, routeAllLabel, "")+
			numbers.field("If nobody answers (when open)", "no_answer", rule.NoAnswer, noAnswerBusyLabel, "")+
			numbers.field("When closed", "closed", rule.Closed, closedAsOpenLabel, "", [2]string{store.ClosedNoAnswer, closedNoAnswerText})+
			editFormActions(editing != nil, "/trunks#"+routingAnchor, fmt.Sprintf(`<button type="submit">%s</button>`, map[bool]string{false: "Add rule", true: "Save rule"}[editing != nil])))
	}
	return panel("Inbound routing", table+`<div id="`+routingAnchor+`">`+formHeading(title, "")+form+`</div>`)
}

func ruleTrunkLabel(t config.TrunkConfig) string {
	label := t.Name + " (" + t.Prefix + ")"
	if !t.Enabled {
		label += " – disabled"
	}
	return label
}

// emergencyPanel chooses the trunk that emergency calls try first.
func (s *Server) emergencyPanel(cfg *config.Config) string {
	numbers := strings.Join(cfg.Security.EmergencyNumbers, ", ")
	if numbers == "" || len(cfg.Trunks) == 0 {
		return ""
	}
	o, err := s.store.Options()
	if err != nil {
		return panel("Emergency calls", `<p class="error">`+html.EscapeString(err.Error())+`</p>`)
	}
	opts := `<option value="0">No preference</option>`
	for _, t := range cfg.Trunks {
		label := t.Name + " (" + t.Prefix + ")"
		if !t.Enabled {
			label += " – disabled"
		}
		opts += fmt.Sprintf(`<option value="%d"%s>%s</option>`, t.ID, selectedAttr(t.ID == o.EmergencyTrunk), html.EscapeString(label))
	}
	return panel("Emergency calls", formPost("/trunks/emergency",
		field("Trunk for "+html.EscapeString(numbers), `<select name="trunk">`+opts+`</select>`)+
			formActions(`<button type="submit">Save</button><span class="cell-detail">These numbers are dialled without a prefix. If this trunk is down or disabled, the call goes over the first enabled trunk that is not down. A trunk with neither registration nor keepalive is never seen as down.</span>`)))
}

func (s *Server) handleEmergencyTrunk(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	id, err := strconv.Atoi(r.FormValue("trunk"))
	if _, ok := s.config().TrunkByIDAny(id); err != nil || (id != 0 && !ok) {
		s.saved(w, r, errors.New("that trunk no longer exists"), "")
		return
	}
	err = s.updateOptions(func(o *store.Options) { o.EmergencyTrunk = id })
	if err == nil && s.log != nil {
		s.log.Info("emergency trunk saved", "id", id, "by", s.userName(r))
	}
	s.saved(w, r, err, "/trunks")
}

// prefixSelect offers the dial prefixes that are not taken. A prefix that cannot be
// dialled (from an older version) is not offered: a working one must be chosen.
func prefixSelect(cfg *config.Config, t config.TrunkConfig, editing bool) string {
	free := cfg.FreeTrunkPrefixes(t.ID)
	opts := ""
	switch {
	case len(free) == 0:
		opts = `<option value="">All of 90–99 are in use</option>`
	case editing && !slices.Contains(free, t.Prefix):
		opts = fmt.Sprintf(`<option value="">Choose (%s does not work)</option>`, html.EscapeString(t.Prefix))
	}
	for _, p := range free {
		opts += fmt.Sprintf(`<option value="%s"%s>%s</option>`, p, selectedAttr(p == t.Prefix), p)
	}
	return `<select name="prefix" required>` + opts + `</select>`
}

func trunkForm(cfg *config.Config, editing *config.TrunkConfig) string {
	// New trunks register: that is how the provider learns where to send calls.
	t := config.TrunkConfig{Transport: "udp", Register: true, Keepalive: "options", Enabled: true}
	if editing != nil {
		t = *editing
	}
	passPlaceholder := "password"
	hidden := ""
	if editing != nil {
		passPlaceholder = "Leave blank to keep current password"
		hidden = hiddenField("id", strconv.Itoa(t.ID))
	}
	ping := ""
	if editing != nil && t.KeepaliveSeconds > 0 {
		ping = strconv.Itoa(int(t.KeepaliveSeconds))
	}
	expiry := ""
	if editing != nil && t.RegisterExpirySeconds > 0 {
		expiry = strconv.Itoa(t.RegisterExpirySeconds)
	}
	mode, _ := config.NormalizeTrunkKeepalive(t.Keepalive)
	if mode == "register" {
		mode = "options"
	}
	opt := func(cur, v, label string) string {
		return fmt.Sprintf(`<option value="%s"%s>%s</option>`, v, selectedAttr(cur == v), label)
	}
	return editPanel(editPanelTitle(editing != nil, "Add trunk", "Edit trunk"), formPost("/trunks/save",
		hidden+
			field("Name", fmt.Sprintf(`<input name="name" placeholder="Provider" required%s>`, valAttr(t.Name)))+
			field("Dial prefix", prefixSelect(cfg, t, editing != nil))+
			field("Server", fmt.Sprintf(`<input name="server" placeholder="sip.provider.com or 203.0.113.5:5060" required%s>`, valAttr(t.Server)))+
			field("Transport", `<select name="transport">`+opt(t.Transport, "udp", "UDP")+opt(t.Transport, "tcp", "TCP")+`</select>`)+
			field("Username", fmt.Sprintf(`<input name="username" placeholder="account (optional)" autocomplete="off"%s>`, valAttr(t.Username)))+
			field("Password", fmt.Sprintf(`<input name="password" type="password" placeholder="%s" autocomplete="new-password">`, html.EscapeString(passPlaceholder)))+
			checkField("Register with the provider (needed to receive calls; needs a username)", fmt.Sprintf(`<input type="checkbox" name="register" value="1"%s>`, checkedAttr(t.Registers())))+
			field("Keepalive", `<select name="keepalive">`+
				opt(mode, "options", "OPTIONS ping (checks the provider, keeps NAT open)")+
				opt(mode, "off", "Off")+`</select>`)+
			field("Keepalive interval (s, empty = default)", fmt.Sprintf(`<input name="keepalive_seconds" placeholder="default"%s>`, valAttr(ping)))+
			field("Register expiry (s, empty = 3600)", fmt.Sprintf(`<input name="register_expiry_seconds" placeholder="3600"%s>`, valAttr(expiry)))+
			field("Inbound hosts", fmt.Sprintf(`<input name="inbound_hosts" placeholder="other addresses the provider calls from, e.g. 198.51.100.0/24"%s>`, valAttr(strings.Join(t.InboundHosts, ", "))))+
			checkField("Enabled", fmt.Sprintf(`<input type="checkbox" name="enabled" value="1"%s>`, checkedAttr(t.Enabled)))+
			editFormActions(editing != nil, "/trunks",
				fmt.Sprintf(`<button type="submit">%s</button>`, html.EscapeString(editSubmitLabel(editing != nil, "trunk")))),
	))
}

// optionalSeconds reads a form number; blank is 0 (use the default).
func optionalSeconds(r *http.Request, name, what string) (int, error) {
	v := strings.TrimSpace(r.FormValue(name))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a whole number of seconds above 0, or blank for the default", what)
	}
	return n, nil
}

func (s *Server) handleTrunkSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	cfg := s.config()
	t := config.TrunkConfig{
		Name:         strings.TrimSpace(r.FormValue("name")),
		Prefix:       strings.TrimSpace(r.FormValue("prefix")),
		Server:       strings.TrimSpace(r.FormValue("server")),
		Transport:    r.FormValue("transport"),
		Username:     strings.TrimSpace(r.FormValue("username")),
		Password:     r.FormValue("password"),
		Register:     r.FormValue("register") == "1",
		Keepalive:    r.FormValue("keepalive"),
		InboundHosts: config.ParseInboundHosts(r.FormValue("inbound_hosts")),
		Enabled:      r.FormValue("enabled") == "1",
	}
	var old *config.TrunkConfig
	if v := r.FormValue("id"); v != "" {
		id, err := strconv.Atoi(v)
		prev, ok := cfg.TrunkByIDAny(id)
		if err != nil || !ok {
			s.saved(w, r, errors.New("that trunk no longer exists"), "")
			return
		}
		if !prev.Editable() {
			s.saved(w, r, errors.New("this trunk is defined in config.toml; change it there"), "")
			return
		}
		old, t.ID = &prev, id
		if t.Password == "" {
			t.Password = prev.Password
		}
	} else {
		t.ID = cfg.NextTrunkID()
	}
	if err := validateTrunkForm(t); err != nil {
		s.saved(w, r, err, "")
		return
	}
	ping, err := optionalSeconds(r, "keepalive_seconds", "Keepalive interval")
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
	t.KeepaliveSeconds = config.Seconds(ping)
	if t.RegisterExpirySeconds, err = optionalSeconds(r, "register_expiry_seconds", "Register expiry"); err != nil {
		s.saved(w, r, err, "")
		return
	}
	if _, err := cfg.WithTrunk(t); err != nil { // same checks as config.toml
		s.saved(w, r, err, "")
		return
	}
	dir := s.trunksDir()
	if err := config.SaveTrunkFile(dir, t); err != nil {
		s.saved(w, r, err, "")
		return
	}
	if err := s.reload(); err != nil { // put the old file back
		if old != nil {
			_ = config.SaveTrunkFile(dir, *old)
		} else {
			_ = config.DeleteTrunkFile(dir, t.ID)
		}
		s.saved(w, r, err, "")
		return
	}
	if s.log != nil {
		s.log.Info("trunk saved", "id", t.ID, "name", t.Name, "by", s.userName(r))
	}
	s.saved(w, r, nil, "/trunks")
}

func validateTrunkForm(t config.TrunkConfig) error {
	switch {
	case t.Name == "":
		return errors.New("enter a name for the trunk")
	case !config.ValidTrunkPrefix(t.Prefix):
		return errors.New("choose a dial prefix from 90 to 99")
	case t.Server == "" || strings.ContainsAny(t.Server, " /@"):
		return errors.New("enter the provider's server as host or host:port")
	case t.Transport != "udp" && t.Transport != "tcp":
		return errors.New("transport must be UDP or TCP")
	}
	return nil
}

func (s *Server) handleTrunkDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	cfg := s.config()
	id, err := strconv.Atoi(r.FormValue("id"))
	t, ok := cfg.TrunkByIDAny(id)
	if err != nil || !ok {
		s.saved(w, r, errors.New("that trunk no longer exists"), "")
		return
	}
	if !t.Editable() {
		s.saved(w, r, errors.New("this trunk is defined in config.toml; remove it there"), "")
		return
	}
	if err := config.DeleteTrunkFile(s.trunksDir(), id); err != nil {
		s.saved(w, r, err, "")
		return
	}
	if err := s.reload(); err != nil {
		_ = config.SaveTrunkFile(s.trunksDir(), t)
		s.saved(w, r, err, "")
		return
	}
	if err := s.store.DeleteTrunkRoute(id); err != nil && s.log != nil {
		s.log.Warn("delete trunk route", "id", id, "error", err)
	}
	// A new trunk may get the same ID; it must not inherit the preference.
	if o, err := s.store.Options(); err == nil && o.EmergencyTrunk == id {
		if err := s.updateOptions(func(o *store.Options) { o.EmergencyTrunk = 0 }); err != nil && s.log != nil {
			s.log.Warn("clear emergency trunk", "id", id, "error", err)
		}
	}
	if s.log != nil {
		s.log.Info("trunk deleted", "id", id, "name", t.Name, "by", s.userName(r))
	}
	s.saved(w, r, nil, "/trunks")
}

// --- status tables shared by the dashboard and the status page ---

func trunkStateBadge(st trunk.Status) string {
	switch st.State {
	case trunk.StateRegistered, trunk.StateReachable:
		return badge("badge-online", st.State)
	case trunk.StateUnreachable, trunk.StateRegisterFailed:
		return badge("badge-error", st.State)
	case trunk.StateChecking:
		return badge("badge-warn", st.State)
	}
	return badge("badge-offline", st.State)
}

// clock shows a time of day with how long ago it was; "—" for none.
func clock(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return fmt.Sprintf("%s (%s ago)", t.Format("15:04:05"), shortDuration(now.Sub(t)))
}

func shortDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func trunkStatusTable(report pbx.StatusReport, now time.Time) string {
	if len(report.Trunks) == 0 {
		return emptyState(`No trunks configured. Add one on the <a href="/trunks">Trunks</a> tab.`)
	}
	var rows strings.Builder
	for _, t := range report.Trunks {
		calls := 0
		for _, c := range report.BridgedCalls {
			if c.Trunk == t.Name {
				calls++
			}
		}
		rows.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%d</td><td class="cell-detail">%s</td></tr>`,
			html.EscapeString(t.Name), html.EscapeString(t.Prefix), html.EscapeString(t.Server),
			html.EscapeString(strings.ToUpper(t.Transport)), yesNo(t.Register), html.EscapeString(t.Keepalive),
			trunkStateBadge(t), html.EscapeString(clock(t.Since, now)), html.EscapeString(clock(t.LastCheck, now)),
			calls, html.EscapeString(t.Detail)))
	}
	return dataTable(th("Trunk", "Prefix", "Server", "Transport", "Registers", "Keepalive", "State", "Since", "Last check", "Calls", "Detail"), rows.String())
}

// extensionLinesTable shows one line per configured extension with the phone
// that is registered for it.
func extensionLinesTable(report pbx.StatusReport, now time.Time) string {
	if len(report.Extensions) == 0 {
		return emptyState(`No extensions configured. Add one on the <a href="/extensions">Extensions</a> tab.`)
	}
	lines := map[string][]int{}
	for i, reg := range report.Registrations {
		lines[reg.Extension] = append(lines[reg.Extension], i)
	}
	var rows strings.Builder
	for _, e := range report.Extensions {
		state := badge("badge-offline", "offline")
		contact, transport, source, device, since, expires := "—", "—", "—", "—", "—", "—"
		if idx := lines[e.Extension]; len(idx) > 0 {
			reg := report.Registrations[idx[len(idx)-1]] // the newest line
			state = badge("badge-online", "registered")
			if reg.Unreachable {
				state = badge("badge-warn", "not answering")
			}
			contact, transport, source = reg.Contact, reg.Transport, reg.Source
			if reg.UserAgent != "" {
				device = reg.UserAgent
			}
			if !reg.Since.IsZero() {
				since = clock(reg.Since, now)
			} else {
				since = "before restart"
			}
			expires = "in " + shortDuration(reg.Expires.Sub(now))
			if n := len(idx) - 1; n > 0 {
				contact += fmt.Sprintf(" (+%d more)", n)
			}
		}
		with := e.InCallWith
		if with == "" {
			with = "—"
		}
		dnd := ""
		if e.DND {
			dnd = " " + badge("badge-warn", "dnd")
		}
		if e.Forward != "" {
			dnd += " " + badge("badge-warn", "→ "+e.Forward)
		}
		if e.NewMessages > 0 {
			dnd += " " + badge("badge-warn", plural(e.NewMessages, "message"))
		}
		rows.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s%s</td><td>%s</td><td>%s</td><td>%s</td><td class="cell-detail">%s</td><td>%s</td><td>%s</td><td>%d</td><td>%s</td></tr>`,
			html.EscapeString(e.Extension), html.EscapeString(e.DisplayName), state, dnd,
			html.EscapeString(contact), html.EscapeString(transport), html.EscapeString(source),
			html.EscapeString(device), html.EscapeString(since), html.EscapeString(expires),
			e.ActiveCalls, html.EscapeString(with)))
	}
	return dataTable(th("Ext", "Name", "State", "Line (contact)", "Transport", "From", "Device", "Registered", "Expires", "Calls", "In call with"), rows.String())
}

// trunkCallsPanel lists calls over trunks now, then the latest ones logged.
func trunkCallsPanel(report pbx.StatusReport, log []store.CallLogEntry, now time.Time) string {
	var b strings.Builder
	var active strings.Builder
	for _, c := range report.BridgedCalls {
		if c.Trunk == "" {
			continue
		}
		state := "connected"
		switch {
		case c.Parked:
			state = "parked"
		case c.HoldActive:
			state = "on hold"
		}
		dur := "—"
		if !c.Since.IsZero() {
			dur = shortDuration(now.Sub(c.Since))
		}
		active.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(c.Trunk), html.EscapeString(c.CallerExt), html.EscapeString(c.CalleeExt), state, dur))
	}
	b.WriteString(`<h3>Now</h3>`)
	if active.Len() == 0 {
		b.WriteString(emptyState("No calls over trunks right now."))
	} else {
		b.WriteString(dataTable(th("Trunk", "Caller", "Callee", "State", "Duration"), active.String()))
	}
	var recent strings.Builder
	n := 0
	for _, e := range log {
		if e.Direction != "inbound-trunk" && e.Direction != "outbound-trunk" {
			continue
		}
		if n++; n > 20 {
			break
		}
		name := e.TrunkName
		if name == "" {
			name = e.TrunkPrefix
		}
		recent.WriteString(fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(e.StartedAt.Local().Format("2006-01-02 15:04:05")), html.EscapeString(name),
			html.EscapeString(strings.TrimSuffix(e.Direction, "-trunk")), html.EscapeString(e.Caller), html.EscapeString(e.Callee)))
	}
	b.WriteString(`<h3>Recent</h3>`)
	if recent.Len() == 0 {
		b.WriteString(emptyState("No trunk calls logged yet."))
	} else {
		b.WriteString(dataTable(th("Time", "Trunk", "Direction", "Caller", "Callee"), recent.String()))
	}
	return panel("Trunk calls", b.String())
}

// trunksDir is where trunk files are written: the directory the loaded
// configuration names, else "trunks" next to config.toml.
func (s *Server) trunksDir() string {
	if d := s.config().TrunksDir(); d != "" {
		return d
	}
	d := s.config().Paths.TrunksDir
	if d == "" {
		d = "trunks"
	}
	if !filepath.IsAbs(d) {
		d = filepath.Join(filepath.Dir(s.cfgPath), d)
	}
	return d
}

// statusReport is the PBX's live state; empty when there is no PBX (tests).
func (s *Server) statusReport() pbx.StatusReport {
	if s.pbx == nil {
		return pbx.StatusReport{}
	}
	return s.pbx.Status()
}

func (s *Server) userName(r *http.Request) string {
	if u := s.currentUser(r); u != nil {
		return u.Username
	}
	return ""
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// keepaliveLabel describes a trunk's OPTIONS ping.
func keepaliveLabel(t config.TrunkConfig) string {
	if !t.Pings() {
		return "off"
	}
	return fmt.Sprintf("OPTIONS every %ds", int(t.KeepaliveInterval().Seconds()))
}
