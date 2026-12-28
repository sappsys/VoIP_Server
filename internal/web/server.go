package web

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/sappsys/VoIP_Server/internal/update"
	"html"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/guard"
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

	updates *update.Checker // nil: no checks
	exe     string          // the running program, replaced by an update
	restart func()          // starts the PBX again after an update; nil: by hand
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
	mux.HandleFunc("/status/", s.auth(s.handleStatus))
	mux.HandleFunc("/extensions", s.auth(s.handleExtensions))
	mux.HandleFunc("/extensions/save", s.auth(s.handleExtensionSave))
	mux.HandleFunc("/extensions/delete", s.auth(s.handleExtensionDelete))
	mux.HandleFunc("/hunt", s.auth(s.handleHunt))
	mux.HandleFunc("/hunt/save", s.auth(s.handleHuntSave))
	mux.HandleFunc("/hunt/delete", s.auth(s.handleHuntDelete))
	mux.HandleFunc("/calls", s.auth(s.handleCalls))
	mux.HandleFunc("/calls/export.csv", s.auth(s.handleCallsExport))
	mux.HandleFunc("/calls/recordings", s.auth(s.handleRecordings))
	mux.HandleFunc("/calls/recordings/file", s.auth(s.handleRecordingFile))
	mux.HandleFunc("/calls/recordings/delete", s.auth(s.handleRecordingDelete))
	mux.HandleFunc("/voicemail", s.auth(s.handleVoicemail))
	mux.HandleFunc("/voicemail/file", s.auth(s.handleVoicemailFile))
	mux.HandleFunc("/voicemail/heard", s.auth(s.handleVoicemailHeard))
	mux.HandleFunc("/voicemail/delete", s.auth(s.handleVoicemailDelete))
	mux.HandleFunc("/voicemail/greeting/", s.auth(s.handleGreeting))
	mux.HandleFunc("/menus", s.auth(s.handleMenus))
	mux.HandleFunc("/menus/save", s.auth(s.handleMenuSave))
	mux.HandleFunc("/menus/delete", s.auth(s.handleMenuDelete))
	mux.HandleFunc("/menus/greeting/", s.auth(s.handleMenuGreeting))
	mux.HandleFunc("/hours", s.auth(s.handleHours))
	mux.HandleFunc("/hours/save", s.auth(s.handleHoursSave))
	mux.HandleFunc("/hours/holiday", s.auth(s.handleHolidayAdd))
	mux.HandleFunc("/hours/holiday/delete", s.auth(s.handleHolidayDelete))
	mux.HandleFunc("/security", s.auth(s.handleSecurity))
	mux.HandleFunc("/security/block", s.auth(s.handleCallerBlock))
	mux.HandleFunc("/security/unblock", s.auth(s.handleCallerUnblock))
	mux.HandleFunc("/security/withheld", s.auth(s.handleWithheld))
	mux.HandleFunc("/security/login", s.auth(s.handleLoginProtection))
	mux.HandleFunc("/security/login/unblock", s.auth(s.handleLoginUnblock))
	mux.HandleFunc("/settings/recording", s.auth(s.handleRecordingSettings))
	mux.HandleFunc("/settings/alerts", s.auth(s.handleAlertSettings))
	mux.HandleFunc("/settings/alerts/test", s.auth(s.handleAlertTest))
	mux.HandleFunc("/conferences", s.auth(s.handleConferences))
	mux.HandleFunc("/conferences/save", s.auth(s.handleConferenceSave))
	mux.HandleFunc("/conferences/delete", s.auth(s.handleConferenceDelete))
	mux.HandleFunc("/paging", s.auth(s.handlePaging))
	mux.HandleFunc("/paging/save", s.auth(s.handlePagingSave))
	mux.HandleFunc("/paging/delete", s.auth(s.handlePagingDelete))
	mux.HandleFunc("/trunks", s.auth(s.handleTrunks))
	mux.HandleFunc("/trunks/route", s.auth(s.handleTrunkRouteSave))
	mux.HandleFunc("/trunks/route/delete", s.auth(s.handleTrunkRouteDelete))
	mux.HandleFunc("/trunks/emergency", s.auth(s.handleEmergencyTrunk))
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
	mux.HandleFunc("/settings/refresh", s.auth(s.handleRefreshSave))
	mux.HandleFunc("/settings/moh/upload", s.auth(s.handleMOHUpload))
	mux.HandleFunc("/settings/moh/playlist", s.auth(s.handleMOHPlaylist))
	mux.HandleFunc("/settings/moh/delete", s.auth(s.handleMOHDelete))
	mux.HandleFunc("/settings/moh/file", s.auth(s.handleMOHFile))
	mux.HandleFunc("/reload", s.auth(s.handleReload))
	mux.HandleFunc("/backup", s.auth(s.handleBackup))
	mux.HandleFunc("/backup/download", s.auth(s.handleBackupDownload))
	mux.HandleFunc("/backup/restore", s.auth(s.handleBackupRestore))
	mux.HandleFunc("/backup/update/check", s.auth(s.handleUpdateCheck))
	mux.HandleFunc("/backup/update/install", s.auth(s.handleUpdateInstall))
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

// statusScript refreshes the live part of a page, see liveSection. It has no external parts: a PBX often has
// no internet access.
const statusScript = `<script>
document.addEventListener("DOMContentLoaded", function () {
  var live = document.getElementById("status-live");
  var seconds = Number(live.dataset.refresh), busy = false;
  if (!seconds) { return; }
  setInterval(function () {
    if (busy) { return; }
    busy = true;
    fetch(live.dataset.src).then(function (res) {
      if (res.redirected) { location.reload(); return null; }
      return res.ok ? res.text() : null;
    }).then(function (html) { if (html !== null) { live.innerHTML = html; } }).catch(function () {}).then(function () { busy = false; });
  }, seconds * 1000);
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
	adminNav, recordingsNav := "", ""
	if s.isAdmin(r) {
		adminNav = `<a href="/security">Security</a><a href="/users">Users</a><a href="/backup">Backup/Update</a>`
		recordingsNav = `<a href="/calls/recordings">Recordings</a>`
	}
	page = strings.Replace(page, "{{ADMIN_NAV}}", adminNav, 1)
	page = strings.Replace(page, "{{RECORDINGS_NAV}}", recordingsNav, 1)
	// Mark the current tab; /trunks/save showing an error is still Trunks.
	tab := `<a href="/` + strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)[0] + `"`
	if strings.HasPrefix(r.URL.Path, "/calls/recordings") {
		tab = `<a href="/calls/recordings"`
	}
	page = strings.Replace(page, tab, tab+` aria-current="page"`, 1)
	page = strings.Replace(page, "{{CONTENT}}", s.alertBanner()+content, 1)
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
	if s.loginBlocked(w, r) {
		return
	}
	user := r.FormValue("username")
	pass := r.FormValue("password")
	u, err := s.store.GetWebUserByUsername(user)
	if err != nil || u == nil || !store.CheckPassword(u.PasswordHash, pass) {
		s.guard().Fail(guard.Web, r.RemoteAddr, user)
		errHTML := `<p class="error">Invalid credentials</p>`
		w.Header().Set("Content-Type", "text/html")
		page := strings.Replace(loginPage, "{{ERR}}", errHTML, 1)
		page = strings.Replace(page, "{{LOOK}}", cookieLook(r).headHTML(), 1)
		page = strings.Replace(page, "{{VERSION}}", version.Version, -1)
		w.Write([]byte(page))
		return
	}
	s.guard().Forget(guard.Web, r.RemoteAddr)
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
	every := s.refreshSeconds(r)
	body := pageHeader("Dashboard", "Live overview; "+refreshText(every)+".") +
		s.updateNotice(admin) +
		liveSection("/dashboard/fragment", every, s.dashboardLiveHTML()) +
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
		activeCallsPanel(report, now) +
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
	for _, n := range sortedExtensions(exts) {
		e := exts[n]
		actions := ""
		if admin {
			actions = rowActions(
				editLink("/extensions?edit="+e.Extension),
				deleteForm("/extensions/delete", "extension", e.Extension),
			)
		}
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(e.Extension), html.EscapeString(e.DisplayName), yesNo(e.Enabled), yesNo(e.CallWaiting), yesNo(e.DND),
			yesNo(e.Voicemail), html.EscapeString(forwardText(e)), actions)
	}
	headers := th("Ext", "Name", "Enabled", "CW", "DND", "Voicemail", "Forwards")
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
				s.extensionServiceFields(editing)+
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
	existing, err := s.loadExtensions()
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
	// What the form does not have, such as do not disturb, stays as it is.
	ext := &config.Extension{Extension: r.FormValue("extension")}
	old, known := existing[ext.Extension]
	if known {
		*ext = *old
	}
	ext.DisplayName = r.FormValue("display_name")
	if p := r.FormValue("password"); p != "" {
		ext.Password = p
	}
	ext.Enabled = r.FormValue("enabled") == "1"
	ext.CallWaiting = r.FormValue("call_waiting") == "1"
	ext.VideoEnabled = r.FormValue("video_enabled") == "1"
	ext.MaxSimultaneousCalls = max
	if ext.Extension == "" {
		http.Error(w, "missing extension", 400)
		return
	}
	if ext.DisplayName == "" {
		ext.DisplayName = ext.Extension
	}
	if err := s.extensionServices(r, ext, old); err != nil {
		s.saved(w, r, err, "")
		return
	}
	if max := s.config().Limits.MaxExtensions; !known && max > 0 && len(existing) >= max {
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
	ext := r.FormValue("extension")
	if err := config.DeleteExtensionFile(s.extDir, ext); err != nil {
		s.saved(w, r, err, "")
		return
	}
	err := s.reloadExtensions()
	if err == nil && s.pbx != nil {
		err = s.pbx.ClearMailbox(ext) // the number may be given to somebody else
	}
	s.saved(w, r, err, "/extensions")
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
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%d</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(g.Number), html.EscapeString(g.Name), html.EscapeString(g.Strategy),
			g.RingTimeoutSeconds, html.EscapeString(strings.Join(members, ", ")), html.EscapeString(g.NoAnswer), yesNo(g.Voicemail), actions)
	}
	headers := th("Number", "Name", "Strategy", "Timeout", "Members", "If nobody answers", "Voicemail")
	if admin {
		headers += th("Actions")
	}

	numberAttrs := ""
	numberVal := ""
	nameVal := ""
	strategy := "simultaneous"
	timeout := "20"
	noAnswer := ""
	voicemail, hasPIN := false, false
	if editing != nil {
		voicemail, hasPIN = editing.Voicemail, editing.VoicemailPIN != ""
		numberAttrs = ` readonly`
		numberVal = editing.Number
		nameVal = editing.Name
		strategy = editing.Strategy
		noAnswer = editing.NoAnswer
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
				field("Ring timeout (seconds, empty = 20)", fmt.Sprintf(`<input name="ring_timeout" placeholder="20"%s>`, valAttr(timeout)))+
				field("Members", fmt.Sprintf(`<input name="members" placeholder="101,102"%s>`, valAttr(editMembers)))+
				s.destinations().field("If nobody answers", "no_answer", noAnswer, "Voicemail if switched on, otherwise busy tone", numberVal)+
				formHeading("Shared voicemail", s.groupVoicemailNote())+
				checkbox("Voicemail", "voicemail", voicemail)+
				voicemailPINFields("PIN for phones outside the group", "none: every phone of the PBX opens the mailbox", hasPIN)+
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
	var old store.HuntGroup
	var lights []string // members whose message light may change
	if g, _ := s.store.GetHuntGroup(id); g != nil {
		old, number = *g, g.Number // the number is that of the mailbox
		lights, _ = s.store.HuntMembers(id)
	}
	noAnswer, err := s.destination(r, "no_answer", "If nobody answers", old.NoAnswer, nil)
	if err == nil && noAnswer == number {
		err = errors.New("a group cannot send its unanswered calls to itself")
	}
	voicemail, pin := r.FormValue("voicemail") == "1", ""
	if err == nil {
		pin, err = voicemailPIN(r, old.VoicemailPIN)
	}
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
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
	if err == nil {
		err = s.store.SetHuntNoAnswer(id, noAnswer)
	}
	if err == nil {
		err = s.store.SetHuntVoicemail(id, voicemail, pin)
	}
	if err == nil && s.pbx != nil && (voicemail || old.Voicemail) {
		for _, m := range members {
			if !slices.Contains(lights, m) {
				lights = append(lights, m)
			}
		}
		s.pbx.RefreshLights(lights)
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
		for _, number := range []string{g.Number, s.config().Features.FeatureCodes().VoicemailLeave + g.Number} {
			if user := s.usedBy(number); user != "" {
				http.Error(w, "group is used by "+user, 400)
				return
			}
		}
	}
	members, _ := s.store.HuntMembers(id)
	err := s.store.DeleteHuntGroup(id)
	if err == nil && g != nil && s.pbx != nil {
		err = s.pbx.ClearMailbox(g.Number) // a new group may get the number
		if g.Voicemail {
			s.pbx.RefreshLights(members)
		}
	}
	s.saved(w, r, err, "/hunt")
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
			html.EscapeString(multicastText(p)), html.EscapeString(strings.Join(members, ", ")), actions)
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
	codec := store.PageCodecPCMU
	channel, phones := 0, paging.AllPhones
	hiddenID := ""
	if editing != nil {
		codeAttrs = ` readonly`
		codeVal = editing.Code
		nameVal = editing.Name
		mode = editing.Mode
		mcastVal = editing.MulticastAddress
		codec = editing.Codec
		channel, phones = editing.Channel, paging.FormatOf(editing).Key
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
				field("Multicast phones", pagePhonesSelect(phones))+
				field("Multicast channel", pageChannelSelect(channel))+
				field("Multicast codec", pageCodecSelect(codec))+
				field("Members", fmt.Sprintf(`<input name="members" placeholder="101,102"%s>`, valAttr(editMembers)))+
				`<p class="cell-detail" id="page-note"></p>`+
				editFormActions(editing != nil, "/paging",
					fmt.Sprintf(`<button type="submit">%s</button>`, html.EscapeString(editSubmitLabel(editing != nil, "group")))),
		)))
	s.renderWithHead(w, r, content, pagingScript)
}

func (s *Server) handlePagingSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	code := strings.TrimPrefix(r.FormValue("code"), "*")
	g := store.PagingGroup{Code: code, Name: r.FormValue("name"), Mode: r.FormValue("mode"),
		MulticastAddress: r.FormValue("multicast_address"), Codec: r.FormValue("codec"), Phones: r.FormValue("phones")}
	members := splitCSV(r.FormValue("members"))
	id := formID(r)
	err := inRange("paging code", code, 80, 99)
	if ch := r.FormValue("channel"); err == nil && ch != "" {
		if g.Channel, err = strconv.Atoi(ch); err != nil {
			err = errors.New("the multicast channel must be a number")
		}
	}
	if err == nil && g.Mode == "multicast" {
		if _, err = paging.ParseMulticastAddress(g.MulticastAddress); err == nil {
			err = paging.CheckChannel(g.Phones, g.Channel)
		}
	}
	if err == nil && g.Codec != "" && g.Codec != store.PageCodecPCMU && g.Codec != store.PageCodecG722 {
		err = errors.New("the multicast codec must be pcmu or g722")
	}
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
	if id > 0 {
		g.ID = id
		err = s.store.UpdatePagingGroup(g)
	} else if err = s.store.CreatePagingGroup(g); err == nil {
		var added *store.PagingGroup
		if added, err = s.store.GetPagingByCode(code); added != nil {
			id = added.ID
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
	trunkID, err := strconv.Atoi(r.FormValue("trunk_id"))
	if _, ok := s.config().TrunkByIDAny(trunkID); err != nil || !ok {
		s.saved(w, r, errors.New("choose the trunk the rule is for"), "")
		return
	}
	oldID, _ := strconv.Atoi(r.FormValue("old_trunk_id"))
	if oldID != 0 && oldID != trunkID {
		if taken, err := s.store.HasTrunkRoute(trunkID); err != nil || taken {
			s.saved(w, r, fmt.Errorf("trunk %d already has a rule: change that one", trunkID), "")
			return
		}
	}
	target, err := chosen(r, "route_target")
	if err != nil {
		s.saved(w, r, fmt.Errorf("Calls ring: %w", err), "")
		return
	}
	route := store.TrunkRoute{TrunkID: trunkID, RouteType: r.FormValue("route_type"), RouteTarget: target}
	if route.RouteType == "" { // the page sends only the number
		route.RouteType = s.routeType(target)
	}
	if route.RouteType == "all" {
		route.RouteTarget = ""
	} else if route.RouteTarget == "" {
		s.saved(w, r, errors.New("enter the extension or group that gets the calls"), "")
		return
	}
	old, err := s.store.GetTrunkRoute(cmp.Or(oldID, trunkID))
	if err != nil || old == nil {
		old = &store.TrunkRoute{}
	}
	if route.RouteType == "number" {
		_, err = s.destination(r, "route_target", "Calls ring", old.RouteTarget, nil)
	} else {
		err = nil
	}
	if err == nil {
		route.NoAnswer, err = s.destination(r, "no_answer", "If nobody answers (when open)", old.NoAnswer, nil)
	}
	if err == nil {
		if closed, _ := chosen(r, "closed"); closed == store.ClosedNoAnswer {
			route.Closed = closed
		} else {
			route.Closed, err = s.destination(r, "closed", "When closed", old.Closed, nil)
		}
	}
	if err == nil {
		err = s.store.SaveTrunkRoute(route)
	}
	if err == nil && oldID != 0 && oldID != trunkID {
		err = s.store.DeleteTrunkRoute(oldID)
	}
	if err == nil && s.log != nil {
		s.log.Info("trunk rule saved", "trunk", trunkID, "by", s.userName(r))
	}
	s.saved(w, r, err, "/trunks")
}

// handleTrunkRouteDelete removes a trunk's rule: its calls ring every extension again.
func (s *Server) handleTrunkRouteDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	trunkID, err := strconv.Atoi(r.FormValue("trunk_id"))
	if err != nil {
		s.saved(w, r, errors.New("no such rule"), "")
		return
	}
	err = s.store.DeleteTrunkRoute(trunkID)
	if err == nil && s.log != nil {
		s.log.Info("trunk rule deleted", "trunk", trunkID, "by", s.userName(r))
	}
	s.saved(w, r, err, "/trunks")
}

// routeType is how a trunk route to a number is stored; no number is every extension.
func (s *Server) routeType(target string) string {
	if target == "" {
		return "all"
	}
	if exts, _ := s.loadExtensions(); exts[target] != nil {
		return "extension"
	}
	if g, _ := s.store.GetHuntGroupByNumber(target); g != nil {
		return "group"
	}
	return "number"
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
		rows += fmt.Sprintf(`<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(u.Username), html.EscapeString(NormalizeRole(u.Role)), html.EscapeString(u.Extension),
			rowActions(
				editLink(fmt.Sprintf("/users?edit=%d", u.ID)),
				deleteForm("/users/delete", "id", fmt.Sprintf("%d", u.ID)),
			))
	}

	usernameAttrs := ""
	usernameVal := ""
	role := RoleUser
	extension := ""
	passRequired := ` required`
	passPlaceholder := "password"
	hiddenID := ""
	if editing != nil {
		usernameAttrs = ` readonly`
		usernameVal = editing.Username
		role = NormalizeRole(editing.Role)
		extension = editing.Extension
		passRequired = ""
		passPlaceholder = "Leave blank to keep current password"
		hiddenID = hiddenField("id", fmt.Sprintf("%d", editing.ID))
	}

	content := pageHeader("Web users", "Users in <code>config.toml</code> are created at startup. A password changed here stays until the entry in the file changes.") +
		panel("Accounts", dataTable(th("User", "Role", "Extension", "Actions"), rows)) +
		editPanel(editPanelTitle(editing != nil, "Add user", "Edit user"), formPost("/users/save",
			hiddenID+
				field("Username", fmt.Sprintf(`<input name="username" required%s%s>`, valAttr(usernameVal), usernameAttrs))+
				field("Password", fmt.Sprintf(`<input name="password" type="password" placeholder="%s"%s>`, html.EscapeString(passPlaceholder), passRequired))+
				roleSelect(role)+
				selectField("Extension (whose voicemail the user may open)", "extension", extension, s.extensionOptions(extension)...)+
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
	extension := strings.TrimSpace(r.FormValue("extension"))
	if exts, _ := s.loadExtensions(); extension != "" && exts[extension] == nil {
		s.saved(w, r, fmt.Errorf("there is no extension %s", extension), "")
		return
	}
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
	s.saved(w, r, s.store.SetWebUserExtension(username, extension), "/users")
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
