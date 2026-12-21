package web

import (
	"crypto/rand"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/paging"
	"github.com/sappsys/VoIP_Server/internal/pbx"
	"github.com/sappsys/VoIP_Server/internal/store"
	"github.com/sappsys/VoIP_Server/internal/version"
	"github.com/sappsys/VoIP_Server/internal/web/auth"
)

type Server struct {
	mohMu sync.Mutex // one change to the hold music at a time

	cfg          atomic.Pointer[config.Config] // replaced by a reload
	cfgPath      string
	extDir       string
	phonebookDir string
	store        *store.Store
	pbx          *pbx.Server
	sessions     *auth.Sessions
	log          *slog.Logger
}

func New(cfg *config.Config, cfgPath, extDir, phonebookDir string, st *store.Store, pbxSrv *pbx.Server, log *slog.Logger) *Server {
	s := &Server{
		cfgPath:      cfgPath,
		extDir:       extDir,
		phonebookDir: phonebookDir,
		store:        st,
		pbx:          pbxSrv,
		sessions:     auth.NewSessions(sessionSecret(cfg.Web.SessionSecret, log), time.Duration(cfg.Web.SessionTTLHours)*time.Hour),
		log:          log,
	}
	s.cfg.Store(cfg)
	return s
}

// publishedSecret is in config.example.toml. Whoever knows the secret can make a
// session cookie for any user, so it must not be used.
const publishedSecret = "change-me-in-production"

func sessionSecret(configured string, log *slog.Logger) string {
	if configured != "" && configured != publishedSecret {
		return configured
	}
	if log != nil {
		log.Warn("web.session_secret is not set; logins end when the server restarts")
	}
	return rand.Text()
}

func (s *Server) config() *config.Config { return s.cfg.Load() }

// reload makes the PBX use the files on disk. Nothing changes if one is invalid.
func (s *Server) reload() error {
	cfg, err := config.LoadConfig(s.cfgPath)
	if err != nil {
		return err
	}
	exts, err := config.LoadExtensions(s.extDir, cfg.Limits.MaxCallsPerExtension)
	if err != nil {
		return err
	}
	s.cfg.Store(cfg)
	if s.pbx != nil {
		s.pbx.ReloadConfig(cfg)
		s.pbx.ReloadExtensions(exts)
	}
	return nil
}

func (s *Server) reloadExtensions() error {
	exts, err := s.loadExtensions()
	if err == nil && s.pbx != nil {
		s.pbx.ReloadExtensions(exts)
	}
	return err
}

// saved finishes a form: back to the list, or the reason why it was not saved.
func (s *Server) saved(w http.ResponseWriter, r *http.Request, err error, next string) {
	if err != nil {
		if s.log != nil {
			s.log.Warn("web change failed", "path", r.URL.Path, "error", err)
		}
		http.Error(w, "Not saved: "+err.Error(), http.StatusBadRequest)
		return
	}
	redirectTo(w, r, next)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/web/", s.handleWebStatic)
	mux.HandleFunc("/", s.auth(s.handleDashboard))
	mux.HandleFunc("/status", s.auth(s.handleStatus))
	mux.HandleFunc("/status/fragment", s.auth(s.handleStatusFragment))
	mux.HandleFunc("/extensions", s.auth(s.handleExtensions))
	mux.HandleFunc("/extensions/save", s.auth(s.handleExtensionSave))
	mux.HandleFunc("/extensions/delete", s.auth(s.handleExtensionDelete))
	mux.HandleFunc("/hunt", s.auth(s.handleHunt))
	mux.HandleFunc("/hunt/save", s.auth(s.handleHuntSave))
	mux.HandleFunc("/hunt/delete", s.auth(s.handleHuntDelete))
	mux.HandleFunc("/conferences", s.auth(s.handleConferences))
	mux.HandleFunc("/conferences/save", s.auth(s.handleConferenceSave))
	mux.HandleFunc("/conferences/delete", s.auth(s.handleConferenceDelete))
	mux.HandleFunc("/paging", s.auth(s.handlePaging))
	mux.HandleFunc("/paging/save", s.auth(s.handlePagingSave))
	mux.HandleFunc("/paging/delete", s.auth(s.handlePagingDelete))
	mux.HandleFunc("/trunks", s.auth(s.handleTrunks))
	mux.HandleFunc("/trunks/route", s.auth(s.handleTrunkRouteSave))
	mux.HandleFunc("/trunks/save", s.auth(s.handleTrunkSave))
	mux.HandleFunc("/trunks/delete", s.auth(s.handleTrunkDelete))
	mux.HandleFunc("/dashboard/fragment", s.auth(s.handleDashboardFragment))
	mux.HandleFunc("/users", s.auth(s.handleUsers))
	mux.HandleFunc("/users/save", s.auth(s.handleUserSave))
	mux.HandleFunc("/users/delete", s.auth(s.handleUserDelete))
	// Remote phonebook: XML endpoints are public (IP phones fetch them without login);
	// the admin management pages require authentication.
	mux.HandleFunc("/phonebook", s.auth(s.handlePhonebook))
	mux.HandleFunc("/phonebook/save", s.auth(s.handlePhonebookSave))
	mux.HandleFunc("/phonebook/delete", s.auth(s.handlePhonebookDelete))
	mux.HandleFunc("/phonebook/", s.handlePhonebookStatic)
	mux.HandleFunc("/settings", s.auth(s.handleSettings))
	mux.HandleFunc("/settings/look", s.auth(s.handleLookSave))
	mux.HandleFunc("/settings/moh/upload", s.auth(s.handleMOHUpload))
	mux.HandleFunc("/settings/moh/playlist", s.auth(s.handleMOHPlaylist))
	mux.HandleFunc("/settings/moh/delete", s.auth(s.handleMOHDelete))
	mux.HandleFunc("/settings/moh/file", s.auth(s.handleMOHFile))
	mux.HandleFunc("/reload", s.auth(s.handleReload))
	mux.HandleFunc("/backup", s.auth(s.handleBackup))
	mux.HandleFunc("/backup/download", s.auth(s.handleBackupDownload))
	mux.HandleFunc("/backup/restore", s.auth(s.handleBackupRestore))
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.currentUser(r) == nil { // also ends the session of a deleted user
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

// statusScript refreshes the status page. It has no external parts: a PBX often has
// no internet access.
const statusScript = `<script>
document.addEventListener("DOMContentLoaded", function () {
  var live = document.getElementById("status-live");
  setInterval(function () {
    fetch(live.dataset.src).then(function (res) {
      if (res.redirected) { location.reload(); return null; }
      return res.ok ? res.text() : null;
    }).then(function (html) { if (html !== null) { live.innerHTML = html; } }).catch(function () {});
  }, 5000);
});
</script>`

func (s *Server) render(w http.ResponseWriter, r *http.Request, content string) {
	s.renderWithHead(w, r, content, "")
}

func (s *Server) renderWithHead(w http.ResponseWriter, r *http.Request, content, extraHead string) {
	page := strings.Replace(layout, "{{VERSION}}", version.Version, -1)
	page = strings.Replace(page, "{{EXTRA_HEAD}}", extraHead, 1)
	look := s.look(r)
	page = strings.Replace(page, "{{LOOK}}", look.headHTML(), 1)
	back := "/settings"
	if r.Method == http.MethodGet {
		back = r.URL.RequestURI()
	}
	page = strings.Replace(page, "{{MODE}}", modeForm(look.mode, back), 1)
	adminNav := ""
	if s.isAdmin(r) {
		adminNav = `<a href="/users">Users</a><a href="/backup">Backup</a>`
	}
	page = strings.Replace(page, "{{ADMIN_NAV}}", adminNav, 1)
	// Mark the current tab; /trunks/save showing an error is still Trunks.
	tab := `<a href="/` + strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)[0] + `"`
	page = strings.Replace(page, tab, tab+` aria-current="page"`, 1)
	page = strings.Replace(page, "{{CONTENT}}", content, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(page))
}

func (s *Server) loadExtensions() (map[string]*config.Extension, error) {
	return config.LoadExtensions(s.extDir, s.config().Limits.MaxCallsPerExtension)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/html")
		page := strings.Replace(loginPage, "{{ERR}}", "", 1)
		page = strings.Replace(page, "{{LOOK}}", cookieLook(r).headHTML(), 1)
		page = strings.Replace(page, "{{VERSION}}", version.Version, -1)
		w.Write([]byte(page))
		return
	}
	user := r.FormValue("username")
	pass := r.FormValue("password")
	u, err := s.store.GetWebUserByUsername(user)
	if err != nil || u == nil || !store.CheckPassword(u.PasswordHash, pass) {
		errHTML := `<p class="error">Invalid credentials</p>`
		w.Header().Set("Content-Type", "text/html")
		page := strings.Replace(loginPage, "{{ERR}}", errHTML, 1)
		page = strings.Replace(page, "{{LOOK}}", cookieLook(r).headHTML(), 1)
		page = strings.Replace(page, "{{VERSION}}", version.Version, -1)
		w.Write([]byte(page))
		return
	}
	s.sessions.Set(w, user)
	s.userLook(u).setCookie(w) // for the sign-in page of this browser
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.sessions.Clear(w)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	admin := s.isAdmin(r)
	body := pageHeader("Dashboard", "Live overview; refreshes every 5 seconds.") +
		`<div id="status-live" data-src="/dashboard/fragment">` + s.dashboardLiveHTML() + `</div>` +
		adminOnly(admin, panel("Reload configuration", formPost("/reload", formActions(`<button type="submit">Reload config</button>`))))
	s.renderWithHead(w, r, body, statusScript)
}

func (s *Server) handleDashboardFragment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(s.dashboardLiveHTML()))
}

// dashboardLiveHTML is the part of the dashboard that refreshes: totals, one
// line per trunk and one line per extension.
func (s *Server) dashboardLiveHTML() string {
	report := s.statusReport()
	now := time.Now()
	cfg := s.config()
	return panel("", statGrid(
		statCard("Extensions configured", fmt.Sprintf("%d", len(report.Extensions)))+
			statCard("Extensions registered", fmt.Sprintf("%d", report.RegisteredCount))+
			statCard("Trunks configured", fmt.Sprintf("%d", len(report.Trunks)))+
			statCard("Trunks connected", fmt.Sprintf("%d", report.TrunksConnected()))+
			statCard("Active calls", fmt.Sprintf("%d", report.ActiveCallCount))+
			statText("SIP listen", fmt.Sprintf("%s:%d", html.EscapeString(cfg.Server.BindHost), cfg.Server.BindPort))+
			statText("Version", html.EscapeString(version.Version)),
	)) +
		panel("Trunks", trunkStatusTable(report, now)) +
		panel("Extensions", extensionLinesTable(report, now))
}

func (s *Server) handleReload(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.saved(w, r, s.reload(), "/")
}

func (s *Server) handleExtensions(w http.ResponseWriter, r *http.Request) {
	exts, _ := s.loadExtensions()
	admin := s.isAdmin(r)
	editExt := r.URL.Query().Get("edit")
	var editing *config.Extension
	if editExt != "" {
		editing = exts[editExt]
	}

	var rows string
	for _, e := range exts {
		actions := ""
		if admin {
			actions = rowActions(
				editLink("/extensions?edit="+e.Extension),
				deleteForm("/extensions/delete", "extension", e.Extension),
			)
		}
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(e.Extension), html.EscapeString(e.DisplayName), yesNo(e.Enabled), yesNo(e.CallWaiting), yesNo(e.DND), actions)
	}
	headers := th("Ext", "Name", "Enabled", "CW", "DND")
	if admin {
		headers += th("Actions")
	}

	extAttrs := ""
	passRequired := ` required`
	passPlaceholder := "password"
	if editing != nil {
		extAttrs = ` readonly`
		passRequired = ""
		passPlaceholder = "Leave blank to keep current password"
	}
	enabled := editing == nil || editing.Enabled
	cw := editing == nil || editing.CallWaiting
	maxCalls := fmt.Sprintf("%d", config.DefaultMaxCallsPerExtension)
	if editing != nil && editing.MaxSimultaneousCalls > 0 {
		maxCalls = fmt.Sprintf("%d", editing.MaxSimultaneousCalls)
	}
	extVal := editExt
	nameVal := ""
	if editing != nil {
		nameVal = editing.DisplayName
	}

	body := pageHeader("Extensions", "Manage SIP extensions, credentials, and call settings.") +
		panel("Configured extensions", dataTable(headers, rows)) +
		adminOnly(admin, editPanel(editPanelTitle(editing != nil, "Add extension", "Edit extension"), formPost("/extensions/save",
			field("Extension", fmt.Sprintf(`<input name="extension" placeholder="101" required%s%s>`, valAttr(extVal), extAttrs))+
				field("Display name", fmt.Sprintf(`<input name="display_name" placeholder="Name"%s>`, valAttr(nameVal)))+
				field("Password", fmt.Sprintf(`<input name="password" placeholder="%s"%s>`, html.EscapeString(passPlaceholder), passRequired))+
				field("Max simultaneous calls", fmt.Sprintf(`<input name="max_simultaneous_calls" placeholder="%d"%s>`, config.DefaultMaxCallsPerExtension, valAttr(maxCalls)))+
				checkField("Enabled", fmt.Sprintf(`<input type="checkbox" name="enabled" value="1"%s>`, checkedAttr(enabled)))+
				checkField("Call waiting", fmt.Sprintf(`<input type="checkbox" name="call_waiting" value="1"%s>`, checkedAttr(cw)))+
				checkField("Video", fmt.Sprintf(`<input type="checkbox" name="video_enabled" value="1"%s>`, checkedAttr(editing != nil && editing.VideoEnabled)))+
				editFormActions(editing != nil, "/extensions",
					fmt.Sprintf(`<button type="submit">%s</button>`, html.EscapeString(editSubmitLabel(editing != nil, "extension")))),
		)))
	s.render(w, r, body)
}

func (s *Server) handleExtensionSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	max := s.config().Limits.MaxCallsPerExtension
	fmt.Sscan(r.FormValue("max_simultaneous_calls"), &max)
	if max <= 0 {
		max = config.DefaultMaxCallsPerExtension
	}
	ext := &config.Extension{
		Extension:            r.FormValue("extension"),
		DisplayName:          r.FormValue("display_name"),
		Password:             r.FormValue("password"),
		Enabled:              r.FormValue("enabled") == "1",
		CallWaiting:          r.FormValue("call_waiting") == "1",
		VideoEnabled:         r.FormValue("video_enabled") == "1",
		MaxSimultaneousCalls: max,
	}
	if ext.Extension == "" {
		http.Error(w, "missing extension", 400)
		return
	}
	if ext.DisplayName == "" {
		ext.DisplayName = ext.Extension
	}
	existing, err := s.loadExtensions()
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
	if old, ok := existing[ext.Extension]; ok {
		ext.DND = old.DND
		ext.Voicemail = old.Voicemail
		if ext.Password == "" {
			ext.Password = old.Password
		}
	} else if max := s.config().Limits.MaxExtensions; max > 0 && len(existing) >= max {
		s.saved(w, r, fmt.Errorf("limits.max_extensions (%d) reached", max), "")
		return
	}
	if ext.Password == "" {
		http.Error(w, "password required", 400)
		return
	}
	if err := config.SaveExtension(s.extDir, ext); err != nil {
		s.saved(w, r, err, "")
		return
	}
	s.saved(w, r, s.reloadExtensions(), "/extensions")
}

func (s *Server) handleExtensionDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	if err := config.DeleteExtensionFile(s.extDir, r.FormValue("extension")); err != nil {
		s.saved(w, r, err, "")
		return
	}
	s.saved(w, r, s.reloadExtensions(), "/extensions")
}

func (s *Server) handleHunt(w http.ResponseWriter, r *http.Request) {
	groups, _ := s.store.ListHuntGroups()
	admin := s.isAdmin(r)
	editID := queryEditID(r)
	var editing *store.HuntGroup
	if editID > 0 {
		editing, _ = s.store.GetHuntGroup(editID)
	}
	editMembers := ""
	if editing != nil {
		if members, err := s.store.HuntMembers(editing.ID); err == nil {
			editMembers = strings.Join(members, ", ")
		}
	}

	var rows string
	for _, g := range groups {
		members, _ := s.store.HuntMembers(g.ID)
		actions := ""
		if admin {
			actions = rowActions(
				editLink(fmt.Sprintf("/hunt?edit=%d", g.ID)),
				deleteForm("/hunt/delete", "id", fmt.Sprintf("%d", g.ID)),
			)
		}
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%d</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(g.Number), html.EscapeString(g.Name), html.EscapeString(g.Strategy),
			g.RingTimeoutSeconds, html.EscapeString(strings.Join(members, ", ")), actions)
	}
	headers := th("Number", "Name", "Strategy", "Timeout", "Members")
	if admin {
		headers += th("Actions")
	}

	numberAttrs := ""
	numberVal := ""
	nameVal := ""
	strategy := "simultaneous"
	timeout := "20"
	if editing != nil {
		numberAttrs = ` readonly`
		numberVal = editing.Number
		nameVal = editing.Name
		strategy = editing.Strategy
		timeout = fmt.Sprintf("%d", editing.RingTimeoutSeconds)
	}
	hiddenID := ""
	if editing != nil {
		hiddenID = hiddenField("id", fmt.Sprintf("%d", editing.ID))
	}

	content := pageHeader("Hunt groups", "Ring groups in the 500–599 range.") +
		panel("Groups", dataTable(headers, rows)) +
		adminOnly(admin, editPanel(editPanelTitle(editing != nil, "Add group", "Edit group"), formPost("/hunt/save",
			hiddenID+
				field("Number", fmt.Sprintf(`<input name="number" placeholder="500" required%s%s>`, valAttr(numberVal), numberAttrs))+
				field("Name", fmt.Sprintf(`<input name="name" placeholder="Sales"%s>`, valAttr(nameVal)))+
				field("Strategy", strategySelect(strategy))+
				field("Ring timeout", fmt.Sprintf(`<input name="ring_timeout" placeholder="20"%s>`, valAttr(timeout)))+
				field("Members", fmt.Sprintf(`<input name="members" placeholder="101,102"%s>`, valAttr(editMembers)))+
				editFormActions(editing != nil, "/hunt",
					fmt.Sprintf(`<button type="submit">%s</button>`, html.EscapeString(editSubmitLabel(editing != nil, "group")))),
		)))
	s.render(w, r, content)
}

func (s *Server) handleHuntSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	timeout := 20
	fmt.Sscan(r.FormValue("ring_timeout"), &timeout)
	name := r.FormValue("name")
	number := r.FormValue("number")
	strategy := r.FormValue("strategy")
	members := splitCSV(r.FormValue("members"))
	id := formID(r)
	if err := inRange("hunt group", number, 500, 599); err != nil {
		s.saved(w, r, err, "")
		return
	}
	var err error
	if id > 0 {
		err = s.store.UpdateHuntGroup(id, name, number, strategy, timeout)
	} else if err = s.store.CreateHuntGroup(name, number, strategy, timeout); err == nil {
		var g *store.HuntGroup
		if g, err = s.store.GetHuntGroupByNumber(number); g != nil {
			id = g.ID
		}
	}
	if err == nil {
		err = s.store.SetHuntMembers(id, members)
	}
	s.saved(w, r, err, "/hunt")
}

func (s *Server) handleHuntDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	var id int64
	fmt.Sscan(r.FormValue("id"), &id)
	g, _ := s.store.GetHuntGroup(id)
	if g != nil {
		if ref, _ := s.store.HuntGroupReferenced(g.Number); ref {
			http.Error(w, "group referenced by trunk route", 400)
			return
		}
	}
	s.saved(w, r, s.store.DeleteHuntGroup(id), "/hunt")
}

func (s *Server) handleConferences(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListConferences()
	admin := s.isAdmin(r)
	editID := queryEditID(r)
	var editing *store.Conference
	if editID > 0 {
		editing, _ = s.store.GetConference(editID)
	}

	var rows string
	for _, c := range list {
		actions := ""
		if admin {
			actions = rowActions(
				editLink(fmt.Sprintf("/conferences?edit=%d", c.ID)),
				deleteForm("/conferences/delete", "id", fmt.Sprintf("%d", c.ID)),
			)
		}
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%d</td><td>%s</td></tr>`,
			html.EscapeString(c.Number), html.EscapeString(c.Name), c.MaxParticipants, actions)
	}
	headers := th("Number", "Name", "Max")
	if admin {
		headers += th("Actions")
	}

	numberAttrs := ""
	numberVal := ""
	nameVal := ""
	maxVal := "16"
	pinPlaceholder := "Leave blank for a room without PIN"
	hiddenID := ""
	if editing != nil {
		numberAttrs = ` readonly`
		numberVal = editing.Number
		nameVal = editing.Name
		maxVal = fmt.Sprintf("%d", editing.MaxParticipants)
		pinPlaceholder = "Leave blank to keep current PIN"
		hiddenID = hiddenField("id", fmt.Sprintf("%d", editing.ID))
	}

	content := pageHeader("Conferences", "Conference rooms in the 600–699 range.") +
		panel("Rooms", dataTable(headers, rows)) +
		adminOnly(admin, editPanel(editPanelTitle(editing != nil, "Add room", "Edit room"), formPost("/conferences/save",
			hiddenID+
				field("Number", fmt.Sprintf(`<input name="number" placeholder="600" required%s%s>`, valAttr(numberVal), numberAttrs))+
				field("Name", fmt.Sprintf(`<input name="name" placeholder="Room"%s>`, valAttr(nameVal)))+
				field("PIN", fmt.Sprintf(`<input name="pin" inputmode="numeric" placeholder="%s">`, html.EscapeString(pinPlaceholder)))+
				field("Max participants", fmt.Sprintf(`<input name="max_participants" placeholder="16"%s>`, valAttr(maxVal)))+
				editFormActions(editing != nil, "/conferences",
					fmt.Sprintf(`<button type="submit">%s</button>`, html.EscapeString(editSubmitLabel(editing != nil, "room")))),
		)))
	s.render(w, r, content)
}

func (s *Server) handleConferenceSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	max := 16
	fmt.Sscan(r.FormValue("max_participants"), &max)
	name := r.FormValue("name")
	number := r.FormValue("number")
	pin := r.FormValue("pin")
	id := formID(r)
	err := inRange("conference", number, 600, 699)
	if strings.Trim(pin, "0123456789") != "" {
		err = errors.New("the PIN is entered on a phone: use digits only")
	}
	switch {
	case err != nil:
	case id > 0:
		err = s.store.UpdateConference(id, name, number, pin, max)
	default:
		err = s.store.CreateConference(name, number, pin, max)
	}
	s.saved(w, r, err, "/conferences")
}

func (s *Server) handleConferenceDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	var id int64
	fmt.Sscan(r.FormValue("id"), &id)
	s.saved(w, r, s.store.DeleteConference(id), "/conferences")
}

func (s *Server) handlePaging(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListPagingGroups()
	admin := s.isAdmin(r)
	editID := queryEditID(r)
	var editing *store.PagingGroup
	if editID > 0 {
		editing, _ = s.store.GetPagingGroup(editID)
	}
	editMembers := ""
	if editing != nil {
		if members, err := s.store.PagingMembers(editing.ID); err == nil {
			editMembers = strings.Join(members, ", ")
		}
	}

	var rows string
	for _, p := range list {
		members, _ := s.store.PagingMembers(p.ID)
		actions := ""
		if admin {
			actions = rowActions(
				editLink(fmt.Sprintf("/paging?edit=%d", p.ID)),
				deleteForm("/paging/delete", "id", fmt.Sprintf("%d", p.ID)),
			)
		}
		rows += fmt.Sprintf(`<tr><td>*%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(p.Code), html.EscapeString(p.Name), html.EscapeString(p.Mode),
			html.EscapeString(p.MulticastAddress), html.EscapeString(strings.Join(members, ", ")), actions)
	}
	headers := th("Code", "Name", "Mode", "Multicast", "Members")
	if admin {
		headers += th("Actions")
	}

	codeAttrs := ""
	codeVal := ""
	nameVal := ""
	mode := "unicast"
	mcastVal := ""
	channelVal := "0"
	hiddenID := ""
	if editing != nil {
		codeAttrs = ` readonly`
		codeVal = editing.Code
		nameVal = editing.Name
		mode = editing.Mode
		mcastVal = editing.MulticastAddress
		channelVal = fmt.Sprintf("%d", editing.Channel)
		hiddenID = hiddenField("id", fmt.Sprintf("%d", editing.ID))
	}

	content := pageHeader("Paging", "Paging groups using codes *80–*99.") +
		panel("Groups", dataTable(headers, rows)) +
		adminOnly(admin, editPanel(editPanelTitle(editing != nil, "Add group", "Edit group"), formPost("/paging/save",
			hiddenID+
				field("Code", fmt.Sprintf(`<input name="code" placeholder="80" required%s%s>`, valAttr(codeVal), codeAttrs))+
				field("Name", fmt.Sprintf(`<input name="name" placeholder="All hands"%s>`, valAttr(nameVal)))+
				field("Mode", modeSelect(mode))+
				field("Multicast address", fmt.Sprintf(`<input name="multicast_address" placeholder="224.0.1.100:10000"%s>`, valAttr(mcastVal)))+
				field("Channel", fmt.Sprintf(`<input name="channel" placeholder="0"%s>`, valAttr(channelVal)))+
				field("Members", fmt.Sprintf(`<input name="members" placeholder="101,102"%s>`, valAttr(editMembers)))+
				editFormActions(editing != nil, "/paging",
					fmt.Sprintf(`<button type="submit">%s</button>`, html.EscapeString(editSubmitLabel(editing != nil, "group")))),
		)))
	s.render(w, r, content)
}

func (s *Server) handlePagingSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	code := strings.TrimPrefix(r.FormValue("code"), "*")
	ch := 0
	fmt.Sscan(r.FormValue("channel"), &ch)
	name := r.FormValue("name")
	mode := r.FormValue("mode")
	mcast := r.FormValue("multicast_address")
	members := splitCSV(r.FormValue("members"))
	id := formID(r)
	err := inRange("paging code", code, 80, 99)
	if err == nil && mode == "multicast" {
		_, err = paging.ParseMulticastAddress(mcast)
	}
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
	if id > 0 {
		err = s.store.UpdatePagingGroup(id, name, code, mode, mcast, ch)
	} else if err = s.store.CreatePagingGroup(name, code, mode, mcast, ch); err == nil {
		var g *store.PagingGroup
		if g, err = s.store.GetPagingByCode(code); g != nil {
			id = g.ID
		}
	}
	if err == nil {
		err = s.store.SetPagingMembers(id, members)
	}
	s.saved(w, r, err, "/paging")
}

func (s *Server) handlePagingDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	var id int64
	fmt.Sscan(r.FormValue("id"), &id)
	s.saved(w, r, s.store.DeletePagingGroup(id), "/paging")
}

// inRange checks a number against the dial plan: others could never be called.
func inRange(what, number string, lo, hi int) error {
	if n, err := strconv.Atoi(number); err != nil || n < lo || n > hi || strconv.Itoa(n) != number {
		return fmt.Errorf("%s must be a number from %d to %d", what, lo, hi)
	}
	return nil
}

func sel(have, want string) string {
	if have == want {
		return "selected"
	}
	return ""
}

func (s *Server) handleTrunkRouteSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	trunkID := 0
	fmt.Sscan(r.FormValue("trunk_id"), &trunkID)
	route := store.TrunkRoute{
		TrunkID:     trunkID,
		RouteType:   r.FormValue("route_type"),
		RouteTarget: strings.TrimSpace(r.FormValue("route_target")),
	}
	if route.RouteType == "all" {
		route.RouteTarget = "" // the box is hidden, but still sent
	} else if route.RouteTarget == "" {
		s.saved(w, r, errors.New("enter the extension or group that gets the calls"), "")
		return
	}
	s.saved(w, r, s.store.SaveTrunkRoute(route), "/trunks")
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		http.Error(w, "admin access required", http.StatusForbidden)
		return
	}
	users, _ := s.store.ListWebUsers()
	editID := queryEditID(r)
	var editing *store.WebUser
	if editID > 0 {
		editing, _ = s.store.GetWebUser(editID)
	}

	var rows string
	for _, u := range users {
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(u.Username), html.EscapeString(NormalizeRole(u.Role)),
			rowActions(
				editLink(fmt.Sprintf("/users?edit=%d", u.ID)),
				deleteForm("/users/delete", "id", fmt.Sprintf("%d", u.ID)),
			))
	}

	usernameAttrs := ""
	usernameVal := ""
	role := RoleUser
	passRequired := ` required`
	passPlaceholder := "password"
	hiddenID := ""
	if editing != nil {
		usernameAttrs = ` readonly`
		usernameVal = editing.Username
		role = NormalizeRole(editing.Role)
		passRequired = ""
		passPlaceholder = "Leave blank to keep current password"
		hiddenID = hiddenField("id", fmt.Sprintf("%d", editing.ID))
	}

	content := pageHeader("Web users", "Users in <code>config.toml</code> are created at startup. A password changed here stays until the entry in the file changes.") +
		panel("Accounts", dataTable(th("User", "Role", "Actions"), rows)) +
		editPanel(editPanelTitle(editing != nil, "Add user", "Edit user"), formPost("/users/save",
			hiddenID+
				field("Username", fmt.Sprintf(`<input name="username" required%s%s>`, valAttr(usernameVal), usernameAttrs))+
				field("Password", fmt.Sprintf(`<input name="password" type="password" placeholder="%s"%s>`, html.EscapeString(passPlaceholder), passRequired))+
				roleSelect(role)+
				editFormActions(editing != nil, "/users",
					fmt.Sprintf(`<button type="submit">%s</button>`, html.EscapeString(editSubmitLabel(editing != nil, "user")))),
		))
	s.render(w, r, content)
}

var errLastAdmin = errors.New("this is the last administrator")

func (s *Server) lastAdmin(id int64) bool {
	users, err := s.store.ListWebUsers()
	if err != nil {
		return true
	}
	is, others := false, 0
	for _, u := range users {
		if NormalizeRole(u.Role) == RoleAdmin {
			if u.ID == id {
				is = true
			} else {
				others++
			}
		}
	}
	return is && others == 0
}

func (s *Server) handleUserSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	username := r.FormValue("username")
	role := NormalizeRole(r.FormValue("role"))
	password := r.FormValue("password")
	id := formID(r)
	if id > 0 {
		if role != RoleAdmin && s.lastAdmin(id) {
			s.saved(w, r, errLastAdmin, "")
			return
		}
		var hash string
		if password != "" {
			var err error
			hash, err = store.HashPassword(password)
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		if err := s.store.UpdateWebUser(id, username, role, hash); err != nil {
			s.saved(w, r, err, "")
			return
		}
	} else {
		if password == "" {
			http.Error(w, "password required", 400)
			return
		}
		hash, err := store.HashPassword(password)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if err := s.store.UpsertWebUser(username, hash, role); err != nil {
			s.saved(w, r, err, "")
			return
		}
	}
	redirectTo(w, r, "/users")
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	var id int64
	fmt.Sscan(r.FormValue("id"), &id)
	if s.lastAdmin(id) {
		s.saved(w, r, errLastAdmin, "")
		return
	}
	s.saved(w, r, s.store.DeleteWebUser(id), "/users")
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
