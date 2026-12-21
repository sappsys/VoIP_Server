package web

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/store"
)

func (s *Server) handleMenus(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListAttendants()
	admin := s.isAdmin(r)
	m := store.Attendant{Enabled: true, TimeoutSeconds: 5, Keys: map[string]string{}}
	editing := false
	if id := queryEditID(r); id > 0 {
		if found, _ := s.store.GetAttendant(id); found != nil {
			m, editing = *found, true
		}
	}

	var rows strings.Builder
	for _, a := range list {
		var keys []string
		for _, k := range store.AttendantKeys {
			if t := a.Keys[string(k)]; t != "" {
				keys = append(keys, string(k)+" → "+t)
			}
		}
		if a.DirectDial {
			keys = append(keys, "extension numbers")
		}
		greeting := badge("badge-online", "yes")
		if !isFile(s.audio().MenuGreeting(a.Number)) {
			greeting = badge("badge-warn", "missing")
		}
		timeout := a.TimeoutTarget
		if timeout == "" {
			timeout = "hang up"
		}
		actions := ""
		if admin {
			id := strconv.FormatInt(a.ID, 10)
			actions = "<td>" + rowActions(editLink("/menus?edit="+id), deleteForm("/menus/delete", "id", id)) + "</td>"
		}
		fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td>%s</tr>`,
			html.EscapeString(a.Number), html.EscapeString(a.Name), yesNo(a.Enabled), greeting,
			html.EscapeString(strings.Join(keys, ", ")), html.EscapeString(timeout), actions)
	}
	table := emptyState("No menus yet.")
	if rows.Len() > 0 {
		headers := th("Number", "Name", "Enabled", "Greeting", "Keys", "No key pressed")
		if admin {
			headers += th("Actions")
		}
		table = dataTable(headers, rows.String())
	}

	readonly, hidden := "", ""
	if editing {
		readonly, hidden = " readonly", hiddenField("id", strconv.FormatInt(m.ID, 10))
	}
	numbers := s.destinations()
	var keys strings.Builder
	for i, k := range store.AttendantKeys {
		keys.WriteString(numbers.field("Key "+string(k), fmt.Sprintf("key%d", i), m.Keys[string(k)], "Not used", ""))
	}
	form := formPost("/menus/save", hidden+
		field("Number", fmt.Sprintf(`<input name="number" placeholder="700" required%s%s>`, valAttr(m.Number), readonly))+
		field("Name", fmt.Sprintf(`<input name="name" placeholder="Main menu"%s>`, valAttr(m.Name)))+
		checkbox("Enabled", "enabled", m.Enabled)+
		formHeading("Keys", "Each key connects to a number: an extension, a hunt group, another menu, a mailbox, or a number outside with the trunk's prefix.")+
		keys.String()+
		checkbox("Callers may also dial an extension or hunt group", "direct_dial", m.DirectDial)+
		formHeading("If no key is pressed", "")+
		field("Wait (seconds)", numberInput("timeout_seconds", m.TimeoutSeconds, 1, 60))+
		numbers.field("Then connect to", "timeout_target", m.TimeoutTarget, "Nobody: ask three times, then hang up", m.Number)+
		editFormActions(editing, "/menus", `<button type="submit">`+editSubmitLabel(editing, "menu")+`</button>`))
	greeting := ""
	if editing {
		greeting = panel("Greeting of menu "+m.Number, s.greetingForms("/menus/greeting", "", "number", m.Number,
			isFile(s.audio().MenuGreeting(m.Number)), "No greeting yet. Record one that tells callers what to press."))
	}
	s.render(w, r, pageHeader("Menus", "“Press 1 for sales…” on the numbers 700–799. Send a trunk's calls to a menu on the Trunks page.")+
		panel("Menus", table)+
		adminOnly(admin, greeting+editPanel(editPanelTitle(editing, "Add menu", "Edit menu"), form)))
}

func (s *Server) handleMenuSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	a, err := s.menuFromForm(r)
	added := a.ID == 0
	if err == nil {
		err = s.store.SaveAttendant(a)
	}
	next := "/menus"
	if err == nil && added { // the greeting comes next
		if m, _ := s.store.GetAttendantByNumber(a.Number); m != nil {
			next = fmt.Sprintf("/menus?edit=%d", m.ID)
		}
	}
	s.saved(w, r, err, next)
}

func (s *Server) menuFromForm(r *http.Request) (store.Attendant, error) {
	a := store.Attendant{ID: formID(r), Name: strings.TrimSpace(r.FormValue("name")), Number: strings.TrimSpace(r.FormValue("number")),
		DirectDial: r.FormValue("direct_dial") == "1", Enabled: r.FormValue("enabled") == "1", Keys: map[string]string{}}
	old := store.Attendant{}
	if a.ID > 0 {
		found, err := s.store.GetAttendant(a.ID)
		if err != nil || found == nil {
			return a, errors.New("that menu no longer exists")
		}
		old = *found
		a.Number = old.Number
	}
	if err := inRange("menu", a.Number, 700, 799); err != nil {
		return a, err
	}
	var err error
	if a.TimeoutSeconds, err = numberField(r, "timeout_seconds", "Wait", 1, 60, 5); err != nil {
		return a, err
	}
	if a.TimeoutTarget, err = s.destination(r, "timeout_target", "No key pressed", old.TimeoutTarget, nil); err != nil {
		return a, err
	}
	for i, k := range store.AttendantKeys {
		target, err := s.destination(r, fmt.Sprintf("key%d", i), "Key "+string(k), old.Keys[string(k)], nil)
		if err != nil {
			return a, err
		}
		if target != "" {
			a.Keys[string(k)] = target
		}
	}
	return a, nil
}

func (s *Server) handleMenuDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	m, err := s.store.GetAttendant(formID(r))
	if err == nil && m != nil {
		if user := s.usedBy(m.Number); user != "" {
			err = fmt.Errorf("menu %s is used by %s", m.Number, user)
		} else if err = s.store.DeleteAttendant(m.ID); err == nil {
			err = removeFile(s.audio().MenuGreeting(m.Number))
		}
	}
	s.saved(w, r, err, "/menus")
}

func (s *Server) handleMenuGreeting(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimPrefix(r.URL.Path, "/menus/greeting/")
	if action != "file" && !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	if action == "upload" {
		if err := limitUpload(w, r); err != nil {
			s.saved(w, r, err, "")
			return
		}
	}
	m, err := s.store.GetAttendantByNumber(r.FormValue("number"))
	if err != nil || m == nil {
		http.Error(w, "there is no such menu", http.StatusNotFound)
		return
	}
	s.greetingAction(w, r, action, s.audio().MenuGreeting(m.Number), fmt.Sprintf("/menus?edit=%d", m.ID))
}
