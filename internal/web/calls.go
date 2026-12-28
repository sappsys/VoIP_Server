package web

import (
	"encoding/csv"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/dialrules"
	"github.com/sappsys/VoIP_Server/internal/store"
)

const callsPerPage = 50

var (
	callDirections = [][2]string{{"", "All"}, {"internal", "Internal"}, {"inbound-trunk", "Inbound trunk"}, {"outbound-trunk", "Outbound trunk"}, {"transfer", "Transfer"}}
	callResults    = [][2]string{{"", "All"}, {store.ResultAnswered, "Answered"}, {store.ResultUnanswered, "Not answered"},
		{store.ResultVoicemail, "Voicemail"}, {store.ResultBlocked, "Blocked"}, {store.ResultRefused, "Not allowed"},
		{store.ResultBusy, "Busy"}, {store.ResultWrongNumber, "Wrong number"}}
)

// callFilter reads the search from the address. Days are those of the server; the last
// one is included.
func callFilter(q url.Values) store.CallFilter {
	f := store.CallFilter{Text: q.Get("q"), Direction: q.Get("direction"), Result: q.Get("result")}
	f.From, _ = time.ParseInLocation(time.DateOnly, q.Get("from"), time.Local)
	if to, err := time.ParseInLocation(time.DateOnly, q.Get("to"), time.Local); err == nil {
		f.To = to.AddDate(0, 0, 1)
	}
	return f
}

func filterQuery(q url.Values) url.Values {
	out := url.Values{}
	for _, k := range []string{"q", "direction", "result", "from", "to"} {
		if v := q.Get(k); v != "" {
			out.Set(k, v)
		}
	}
	return out
}

func (s *Server) handleCalls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := callFilter(q)
	admin := s.isAdmin(r)
	total, err := s.store.CountCalls(f)
	page, _ := strconv.Atoi(q.Get("page"))
	last := max(1, (total+callsPerPage-1)/callsPerPage)
	page = min(max(page, 1), last)
	var list []store.CallLogEntry
	if err == nil {
		list, err = s.store.SearchCalls(f, callsPerPage, (page-1)*callsPerPage)
	}
	if err != nil {
		http.Error(w, "the call log cannot be read: "+err.Error(), http.StatusInternalServerError)
		return
	}
	query := filterQuery(q)
	export := "/calls/export.csv?" + query.Encode()
	dateInput := func(name string) string {
		return fmt.Sprintf(`<input type="date" name="%s"%s>`, name, valAttr(q.Get(name)))
	}
	search := `<form class="form-stack" method="get" action="/calls">` +
		field("Number or name", fmt.Sprintf(`<input type="search" name="q" placeholder="Part of a number, name or trunk"%s>`, valAttr(q.Get("q")))) +
		selectField("Direction", "direction", f.Direction, callDirections...) +
		selectField("Result", "result", f.Result, callResults...) +
		field("From", dateInput("from")) + field("To", dateInput("to")) +
		formActions(`<button type="submit">Search</button><a class="btn-secondary" href="/calls">Show all</a><a class="btn-secondary" href="`+html.EscapeString(export)+`">Export as CSV</a>`) + `</form>`

	table := emptyState("No calls found.")
	if len(list) > 0 {
		table = s.callTable(list, admin, r.URL.RequestURI())
	}
	link := func(n int, label string) string {
		if n < 1 || n > last {
			return ""
		}
		query.Set("page", strconv.Itoa(n))
		return `<a class="btn-secondary btn-sm" href="/calls?` + html.EscapeString(query.Encode()) + `">` + label + `</a>`
	}
	pager := fmt.Sprintf(`<div class="pager"><span class="cell-detail">%s · page %d of %d</span>%s%s</div>`,
		plural(total, "call"), page, last, link(page-1, "Newer"), link(page+1, "Older"))
	lead := "Every call since the log began."
	if admin {
		lead += ` Recorded calls are on the <a href="/calls/recordings">Recordings</a> page.`
	}
	s.render(w, r, pageHeader("Calls", lead)+panel("Search", search)+panel("Call log", pager+table))
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func (s *Server) callTable(list []store.CallLogEntry, admin bool, back string) string {
	block := s.blockButtons(admin, back)
	var rows strings.Builder
	for _, e := range list {
		caller := html.EscapeString(e.Caller)
		if e.CallerName != "" && e.CallerName != e.Caller {
			caller += ` <span class="cell-detail">` + html.EscapeString(e.CallerName) + `</span>`
		}
		length := "—"
		if e.Seconds > 0 {
			length = trackLength(time.Duration(e.Seconds) * time.Second)
		}
		fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td>%s</tr>`,
			e.StartedAt.Local().Format("2006-01-02 15:04:05"), html.EscapeString(e.Direction), caller, html.EscapeString(e.Callee),
			html.EscapeString(trunkLabel(e)), resultBadge(e.Result), length, block(e))
	}
	headers := th("Time", "Direction", "Caller", "Callee", "Trunk", "Result", "Length")
	if admin {
		headers += th("Caller blocking")
	}
	return dataTable(headers, rows.String())
}

func trunkLabel(e store.CallLogEntry) string {
	switch {
	case e.TrunkName != "":
		return e.TrunkName
	case e.TrunkPrefix != "":
		return e.TrunkPrefix
	}
	return "—"
}

func resultBadge(result string) string {
	switch result {
	case "":
		return "—"
	case store.ResultAnswered:
		return badge("badge-online", result)
	case store.ResultVoicemail:
		return badge("badge-warn", result)
	case store.ResultBlocked, store.ResultRefused:
		return badge("badge-error", result)
	}
	return badge("badge-offline", result)
}

// blockButtons returns the last cell of call log rows: a button that blocks the
// caller of a call from outside.
func (s *Server) blockButtons(admin bool, back string) func(store.CallLogEntry) string {
	if !admin {
		return func(store.CallLogEntry) string { return "" }
	}
	blocked, _ := s.store.ListBlockedCallers()
	cc := s.config().Security.CountryCode
	return func(e store.CallLogEntry) string {
		if e.Direction != "inbound-trunk" || dialrules.Withheld(e.Caller) {
			return "<td></td>"
		}
		for _, b := range blocked {
			if dialrules.Matches(b.Number, e.Caller, cc) {
				return `<td class="cell-detail">blocked</td>`
			}
		}
		return "<td>" + actionForm("/security/block", "btn-danger", "Block", "Block all calls from "+onlyDialable(e.Caller)+"?",
			"number", e.Caller, "note", "from the call log", "back", back) + "</td>"
	}
}

// onlyDialable makes a number from outside safe inside a script.
func onlyDialable(number string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("+0123456789*#", r) {
			return r
		}
		return -1
	}, number)
}

// csvCell keeps spreadsheets from running a caller's name as a formula. Telephone
// numbers with a plus are harmless and stay as they are.
func csvCell(v string) string {
	if v == "" || !strings.ContainsRune("=+-@\t\r\n", rune(v[0])) {
		return v
	}
	if v[0] == '+' && len(v) > 1 && strings.Trim(v[1:], "0123456789") == "" {
		return v
	}
	return "'" + v
}

func (s *Server) handleCallsExport(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.SearchCalls(callFilter(r.URL.Query()), -1, 0)
	if err != nil {
		http.Error(w, "the call log cannot be read: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="calls-%s.csv"`, time.Now().Format("20060102-150405")))
	_, _ = w.Write([]byte("\ufeff")) // spreadsheets then read names with accents correctly
	out := csv.NewWriter(w)
	_ = out.Write([]string{"Time", "Direction", "Caller", "Caller name", "Callee", "Trunk", "Result", "Seconds"})
	for _, e := range list {
		trunk := trunkLabel(e)
		if trunk == "—" {
			trunk = ""
		}
		row := []string{e.StartedAt.Local().Format("2006-01-02 15:04:05"), e.Direction, e.Caller, e.CallerName, e.Callee, trunk, e.Result, strconv.Itoa(e.Seconds)}
		for i := range row {
			row[i] = csvCell(row[i])
		}
		_ = out.Write(row)
	}
	out.Flush()
}

// --- recordings ---

func (s *Server) handleRecordings(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	const most = 500
	list, err := s.store.ListRecordings(most)
	if err != nil {
		http.Error(w, "the recordings cannot be read: "+err.Error(), http.StatusInternalServerError)
		return
	}
	body := emptyState("No calls have been recorded.")
	if len(list) > 0 {
		var rows strings.Builder
		for _, rec := range list {
			src := fmt.Sprintf("/calls/recordings/file?id=%d", rec.ID)
			trunk := rec.TrunkName
			if trunk == "" {
				trunk = "—"
			}
			listen, download := player(src), `<a class="btn-secondary btn-sm" href="`+src+`&amp;download=1">Download</a>`
			if !isFile(s.audio().Recording(rec.File)) {
				listen, download = `<span class="cell-detail">the audio file is missing</span>`, ""
			}
			fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td><div class="row-actions">%s%s</div></td></tr>`,
				rec.StartedAt.Local().Format("2006-01-02 15:04:05"), html.EscapeString(rec.Caller), html.EscapeString(rec.Callee), html.EscapeString(trunk),
				trackLength(time.Duration(rec.Seconds)*time.Second), listen, download,
				actionForm("/calls/recordings/delete", "btn-danger", "Delete", "Delete this recording?", "id", strconv.FormatInt(rec.ID, 10)))
		}
		body = `<div class="moh-table">` + dataTable(th("Time", "Caller", "Callee", "Trunk", "Length", "Listen", "Actions"), rows.String()) + `</div>`
		if len(list) == most {
			body = `<p class="status-meta">The latest ` + strconv.Itoa(most) + ` are shown.</p>` + body
		}
	}
	o, _ := s.store.Options()
	keep := "Recordings are kept until you delete them."
	if o.RecordingDays > 0 {
		keep = fmt.Sprintf("Recordings are deleted after %s.", plural(o.RecordingDays, "day"))
	}
	s.render(w, r, pageHeader("Recordings", keep+` Change this in <a href="/settings">Settings</a>. Which calls are recorded is set for each <a href="/extensions">extension</a>. Back to <a href="/calls">Calls</a>.`)+
		panel("Recorded calls", body))
}

func (s *Server) handleRecordingFile(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	rec, err := s.store.GetRecording(id)
	if err != nil || rec == nil {
		http.Error(w, "there is no such recording", http.StatusNotFound)
		return
	}
	serveWAV(w, r, s.audio().Recording(rec.File), "call-"+rec.StartedAt.Local().Format("20060102-150405")+".wav")
}

func (s *Server) handleRecordingDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	err := errNoPBX
	if s.pbx != nil {
		err = s.pbx.DeleteRecording(formID(r))
	}
	if err == nil && s.log != nil {
		s.log.Info("recording deleted", "id", formID(r), "by", s.userName(r))
	}
	s.saved(w, r, err, "/calls/recordings")
}

var errNotANumber = errors.New("enter a telephone number, with * at the end for all numbers that start like it")
