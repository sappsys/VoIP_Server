package web

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/store"
)

// mayOpen reports whether the signed-in user may open a mailbox: administrators any,
// others that of their own extension and of the hunt groups it is in.
func (s *Server) mayOpen(r *http.Request, mailbox string) bool {
	u := s.currentUser(r)
	return u != nil && mailbox != "" && (u.Role == RoleAdmin || u.Extension == mailbox || s.sharesMailbox(u.Extension, mailbox))
}

func (s *Server) sharesMailbox(ext, group string) bool {
	if ext == "" {
		return false
	}
	groups, _ := s.store.GroupMailboxesOf(ext)
	return slices.Contains(groups, group)
}

// mailbox is that of an extension or of a hunt group.
type mailbox struct {
	number, name string
	on, group    bool
}

func (s *Server) allMailboxes() []mailbox {
	exts, _ := s.loadExtensions()
	var list []mailbox
	for _, n := range sortedExtensions(exts) {
		list = append(list, mailbox{number: n, name: exts[n].DisplayName, on: exts[n].Voicemail})
	}
	groups, _ := s.store.ListHuntGroups()
	for _, g := range groups {
		list = append(list, mailbox{number: g.Number, name: g.Name, on: g.Voicemail, group: true})
	}
	return list
}

func (s *Server) findMailbox(number string) (mailbox, bool) {
	list := s.allMailboxes()
	i := slices.IndexFunc(list, func(m mailbox) bool { return m.number == number })
	if i < 0 {
		return mailbox{}, false
	}
	return list[i], true
}

func (s *Server) groupVoicemailNote() string {
	note := "Takes calls that nobody in the group answers, after \"If nobody answers\" was tried. The message light of all members goes on."
	if code := s.config().Features.FeatureCodes().Voicemail; code != "" {
		note += " Dial " + code + " and the group's number to listen."
	}
	return note
}

// heardScript marks a new message as heard when it is played.
const heardScript = `<script>
document.addEventListener("DOMContentLoaded", function () {
  document.querySelectorAll("tr[data-new] audio").forEach(function (a) {
    a.addEventListener("play", function () {
      var row = a.closest("tr"), body = new URLSearchParams({id: row.dataset.new, heard: "1"});
      fetch("/voicemail/heard", {method: "POST", body: body}).then(function (res) {
        if (!res.ok) { return; }
        var b = row.querySelector(".badge");
        b.className = "badge badge-offline";
        b.textContent = "heard";
      }).catch(function () {});
    }, {once: true});
  });
});
</script>`

func (s *Server) handleVoicemail(w http.ResponseWriter, r *http.Request) {
	u := s.currentUser(r)
	if u == nil {
		redirectTo(w, r, "/login")
		return
	}
	admin := u.Role == RoleAdmin
	box := r.URL.Query().Get("box")
	if !admin && !s.mayOpen(r, box) {
		box = u.Extension
	}
	lead := "Messages callers left."
	if code := s.config().Features.FeatureCodes().Voicemail; code != "" {
		lead += " On the phone, dial <code>" + html.EscapeString(code) + "</code>, for a hunt group followed by its number."
	}
	body := pageHeader("Voicemail", lead)
	groups, _ := s.store.GroupMailboxesOf(u.Extension)
	if admin || len(groups) > 0 {
		var rows strings.Builder
		for _, m := range s.allMailboxes() {
			if !admin && !s.mayOpen(r, m.number) {
				continue
			}
			fresh, heard, _ := s.store.CountVoicemail(m.number)
			if !m.on && fresh+heard == 0 {
				continue
			}
			state := badge("badge-online", "on")
			if !m.on {
				state = badge("badge-offline", "off")
			}
			fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%d</td><td>%d</td><td>%s</td><td><a class="btn-secondary btn-sm" href="/voicemail?box=%s">Open</a></td></tr>`,
				html.EscapeString(m.number), html.EscapeString(m.name), state, fresh, heard,
				yesNo(isFile(s.audio().Greeting(m.number))), url.QueryEscape(m.number))
		}
		list := emptyState("There is no voicemail yet. Switch it on in the settings of an extension or a hunt group.")
		if rows.Len() > 0 {
			list = dataTable(th("Number", "Name", "Voicemail", "New", "Heard", "Own greeting", ""), rows.String())
		}
		body += panel("Mailboxes", list)
	}
	switch {
	case box == "" && admin:
	case box == "":
		body += panel("", emptyState("Your account has no extension. An administrator can set it on the Users page."))
	default:
		m, ok := s.findMailbox(box)
		if !ok {
			body += panel("", emptyState("There is no mailbox "+box+"."))
			break
		}
		body += s.mailboxPanels(m, u.Extension)
	}
	s.renderWithHead(w, r, body, heardScript)
}

// mailboxPanels shows the messages and the greeting. phone is the user's extension.
func (s *Server) mailboxPanels(mb mailbox, phone string) string {
	box, name := mb.number, mb.name
	list, err := s.store.ListVoicemail(box)
	if err != nil {
		return panel("Messages", `<p class="error">`+html.EscapeString(err.Error())+`</p>`)
	}
	table := emptyState("No messages.")
	if len(list) > 0 {
		var rows strings.Builder
		for i := len(list) - 1; i >= 0; i-- { // newest first
			m := list[i]
			id := strconv.FormatInt(m.ID, 10)
			src := "/voicemail/file?id=" + id
			state, attr, other, set := badge("badge-offline", "heard"), "", "Mark as new", "0"
			if !m.Heard {
				state, attr, other, set = badge("badge-online", "new"), ` data-new="`+id+`"`, "Mark as heard", "1"
			}
			listen, download := player(src), `<a class="btn-secondary btn-sm" href="`+src+`&amp;download=1">Download</a>`
			if !isFile(s.audio().Message(m.Mailbox, m.File)) {
				listen, download = `<span class="cell-detail">the audio file is missing</span>`, ""
			}
			fmt.Fprintf(&rows, `<tr%s><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td><div class="row-actions">%s%s%s</div></td></tr>`,
				attr, state, m.CreatedAt.Local().Format("2006-01-02 15:04"), callerLabel(m), trackLength(time.Duration(m.Seconds)*time.Second), listen, download,
				actionForm("/voicemail/heard", "btn-secondary", other, "", "id", id, "heard", set),
				actionForm("/voicemail/delete", "btn-danger", "Delete", "Delete this message?", "id", id))
		}
		table = `<div class="moh-table">` + dataTable(th("State", "Time", "From", "Length", "Listen", "Actions"), rows.String()) + `</div>`
	}
	title := "Messages for " + box
	if name != "" && name != box {
		title += " · " + name
	}
	if !mb.on {
		table = `<p class="status-meta">Voicemail is switched off for this number.</p>` + table
	}
	standard := "Callers hear the standard greeting, which says the extension number."
	if mb.group {
		standard = "Callers hear the standard greeting, which says that nobody is available."
	} else {
		phone = box
	}
	return panel(title, table) + panel("Greeting", s.greetingForms("/voicemail/greeting", phone, "box", box,
		isFile(s.audio().Greeting(box)), standard))
}

func callerLabel(m store.VoicemailMessage) string {
	if m.Caller == "" {
		return `<span class="cell-detail">withheld</span>`
	}
	out := html.EscapeString(m.Caller)
	if m.CallerName != "" && m.CallerName != m.Caller {
		out += ` <span class="cell-detail">` + html.EscapeString(m.CallerName) + `</span>`
	}
	return out
}

// message returns the message a request is about, if the user may have it.
func (s *Server) message(w http.ResponseWriter, r *http.Request) *store.VoicemailMessage {
	m, err := s.store.GetVoicemail(formID(r))
	if err != nil || m == nil || !s.mayOpen(r, m.Mailbox) {
		http.Error(w, "there is no such message", http.StatusNotFound)
		return nil
	}
	return m
}

func (s *Server) handleVoicemailFile(w http.ResponseWriter, r *http.Request) {
	if m := s.message(w, r); m != nil {
		serveWAV(w, r, s.audio().Message(m.Mailbox, m.File), "voicemail-"+m.CreatedAt.Local().Format("20060102-150405")+".wav")
	}
}

func (s *Server) handleVoicemailHeard(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	if m := s.message(w, r); m != nil {
		err := errNoPBX
		if s.pbx != nil {
			err = s.pbx.MarkVoicemail(m.ID, r.FormValue("heard") == "1")
		}
		s.saved(w, r, err, "/voicemail?box="+url.QueryEscape(m.Mailbox))
	}
}

func (s *Server) handleVoicemailDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	if m := s.message(w, r); m != nil {
		err := errNoPBX
		if s.pbx != nil {
			err = s.pbx.DeleteVoicemail(m.ID)
		}
		s.saved(w, r, err, "/voicemail?box="+url.QueryEscape(m.Mailbox))
	}
}

// handleGreeting serves and changes the greeting of a mailbox.
func (s *Server) handleGreeting(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimPrefix(r.URL.Path, "/voicemail/greeting/")
	if action != "file" && !requirePOST(w, r) {
		return
	}
	if action == "upload" {
		if err := limitUpload(w, r); err != nil {
			s.saved(w, r, err, "")
			return
		}
	}
	box := r.FormValue("box")
	if _, ok := s.findMailbox(box); !ok || !s.mayOpen(r, box) {
		http.Error(w, "there is no such mailbox", http.StatusNotFound)
		return
	}
	if u := s.currentUser(r); action == "record" && u.Role != RoleAdmin && r.FormValue("phone") != u.Extension {
		s.saved(w, r, fmt.Errorf("you can only use your own phone, extension %s", u.Extension), "")
		return
	}
	s.greetingAction(w, r, action, s.audio().Greeting(box), "/voicemail?box="+url.QueryEscape(box))
}

func (s *Server) greetingAction(w http.ResponseWriter, r *http.Request, action, path, next string) {
	var err error
	switch action {
	case "file":
		serveWAV(w, r, path, "greeting.wav")
		return
	case "upload":
		err = receiveGreeting(r, path)
	case "record":
		err = s.recordFrom(r, path)
	case "delete":
		err = removeFile(path)
	default:
		http.NotFound(w, r)
		return
	}
	s.saved(w, r, err, next)
}
