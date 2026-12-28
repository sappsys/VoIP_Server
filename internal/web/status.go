package web

import (
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/pbx"
)

// handleStatus sends the old Status page to the Dashboard, which shows what it did.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/", http.StatusFound)
}

// activeCallsPanel lists the calls in progress: connected, on hold, parked or still
// connecting, with how long each has lasted, and the park slots in use.
func activeCallsPanel(report pbx.StatusReport, now time.Time) string {
	var rows strings.Builder
	for _, c := range report.BridgedCalls {
		state := "connected"
		switch {
		case c.Parked:
			state = "parked"
		case c.HoldActive:
			state = "on hold"
		case c.TransferReady:
			state = "transfer ready"
		}
		trunkName, dur := c.Trunk, "—"
		if trunkName == "" {
			trunkName = "—"
		}
		if !c.Since.IsZero() {
			dur = shortDuration(now.Sub(c.Since))
		}
		fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(c.CallerExt), html.EscapeString(c.CalleeExt), html.EscapeString(trunkName), state, dur)
	}
	for _, sess := range report.Connecting {
		fmt.Fprintf(&rows, `<tr><td>%s</td><td>%s</td><td>—</td><td>connecting</td><td>—</td></tr>`,
			html.EscapeString(sess.Caller), html.EscapeString(sess.Callee))
	}
	body := emptyState("No active calls.")
	if rows.Len() > 0 {
		body = dataTable(th("Caller", "Callee", "Trunk", "State", "Duration"), rows.String())
	}
	if len(report.ParkedSlots) > 0 {
		var slots []string
		for _, slot := range report.ParkedSlots {
			slots = append(slots, html.EscapeString(slot))
		}
		body += `<p class="status-meta">Parked in ` + strings.Join(slots, ", ") + `</p>`
	}
	return panel("Active calls", body)
}
