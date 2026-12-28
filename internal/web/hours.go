package web

import (
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/hours"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// weekdays start on Monday.
var weekdays = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

func (s *Server) handleHours(w http.ResponseWriter, r *http.Request) {
	tt, err := s.store.Timetable()
	if err != nil {
		http.Error(w, "the opening hours cannot be read: "+err.Error(), http.StatusInternalServerError)
		return
	}
	admin := s.isAdmin(r)
	now := time.Now()
	open, why := tt.OpenAt(now)
	state := badge("badge-online", "open")
	if !open {
		state = badge("badge-warn", "closed")
	}
	body := pageHeader("Opening hours", "Outside them, incoming calls go where the trunk's rule says under “When closed”, in Inbound routing on the <a href=\"/trunks\">Trunks</a> page.") +
		panel("Now", fmt.Sprintf(`<p>%s <span class="cell-detail">%s · the server's time is %s</span></p>`, state, html.EscapeString(why), html.EscapeString(now.Format("Monday 15:04 MST"))))

	if admin {
		var days strings.Builder
		for _, d := range weekdays {
			days.WriteString(field(d.String(), fmt.Sprintf(`<input name="day%d" placeholder="closed"%s>`, d, valAttr(tt.Week[d]))))
		}
		mode := tt.Mode
		if mode == "" {
			mode = hours.Auto
		}
		body += panel("Timetable", formPost("/hours/save",
			checkbox("Use opening hours", "enabled", tt.Enabled)+
				selectField("Right now", "mode", mode, [2]string{hours.Auto, "Follow the timetable"}, [2]string{hours.Open, "Open until I change it back"}, [2]string{hours.Closed, "Closed until I change it back"})+
				formHeading("Week", "Times like 09:00-17:30, with a comma between several: 09:00-12:30, 13:30-17:30. Leave a closed day empty.")+
				days.String()+formActions(`<button type="submit">Save</button>`)))
	} else {
		var rows strings.Builder
		for _, d := range weekdays {
			times := tt.Week[d]
			if times == "" {
				times = "closed"
			}
			fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td></tr>`, d, html.EscapeString(times))
		}
		body += panel("Timetable", dataTable(th("Day", "Open"), rows.String()))
	}

	list := emptyState("No holidays entered.")
	if len(tt.Holidays) > 0 {
		var rows strings.Builder
		for _, h := range tt.Holidays {
			del := ""
			if admin {
				del = "<td>" + deleteForm("/hours/holiday/delete", "id", strconv.FormatInt(h.ID, 10)) + "</td>"
			}
			fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td>%s</tr>`, html.EscapeString(h.From), html.EscapeString(h.To), html.EscapeString(h.Name), del)
		}
		headers := th("From", "To", "Name")
		if admin {
			headers += th("")
		}
		list = dataTable(headers, rows.String())
	}
	body += panel("Holidays", list) + adminOnly(admin, panel("Add holiday", formPost("/hours/holiday",
		field("First day", `<input type="date" name="from" required>`)+field("Last day", `<input type="date" name="to">`)+
			field("Name", `<input name="name" placeholder="Christmas">`)+
			formActions(`<button type="submit">Add holiday</button><span class="cell-detail">Closed all day. Leave the last day empty for a single day.</span>`))))
	s.render(w, r, body)
}

func (s *Server) handleHoursSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	var week [7]string
	for d := range week {
		week[d] = strings.TrimSpace(r.FormValue(fmt.Sprintf("day%d", d)))
	}
	mode := r.FormValue("mode")
	if mode != hours.Open && mode != hours.Closed {
		mode = hours.Auto
	}
	err := s.store.SaveOpeningHours(week)
	if err == nil {
		err = s.store.UpdateOptions(func(o *store.Options) { o.HoursEnabled, o.HoursMode = r.FormValue("enabled") == "1", mode })
	}
	s.saved(w, r, err, "/hours")
}

func (s *Server) handleHolidayAdd(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.saved(w, r, s.store.AddHoliday(hours.Holiday{From: r.FormValue("from"), To: r.FormValue("to"), Name: strings.TrimSpace(r.FormValue("name"))}), "/hours")
}

func (s *Server) handleHolidayDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.saved(w, r, s.store.DeleteHoliday(formID(r)), "/hours")
}
