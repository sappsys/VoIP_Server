package web

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/store"
)

// refreshChoices are the seconds between refreshes of the live pages; 0 is never.
var refreshChoices = []int{1, 2, 5, 10, 30, 60, 0}

func (s *Server) refreshSeconds(r *http.Request) int {
	u := s.currentUser(r)
	if u == nil {
		return store.DefaultWebRefresh
	}
	n, err := s.store.WebRefresh(u.ID)
	if err != nil && s.log != nil {
		s.log.Warn("read web refresh interval", "user", u.Username, "error", err)
	}
	if !slices.Contains(refreshChoices, n) {
		return store.DefaultWebRefresh
	}
	return n
}

// refreshText ends a sentence about a live page.
func refreshText(seconds int) string {
	switch seconds {
	case 0:
		return "automatic refresh is off"
	case 1:
		return "refreshes every second"
	}
	return fmt.Sprintf("refreshes every %d seconds", seconds)
}

// liveSection is the part of a page that statusScript replaces with what src returns.
func liveSection(src string, seconds int, content string) string {
	return fmt.Sprintf(`<div id="status-live" data-src="%s" data-refresh="%d">%s</div>`, html.EscapeString(src), seconds, content)
}

func refreshPanel(cur int) string {
	var opts strings.Builder
	for _, n := range refreshChoices {
		label := fmt.Sprintf("Every %d seconds", n)
		switch n {
		case 0:
			label = "Off"
		case 1:
			label = "Every second"
		}
		fmt.Fprintf(&opts, `<option value="%d"%s>%s</option>`, n, selectedAttr(n == cur), label)
	}
	return panel("Live pages", formPost("/settings/refresh",
		field("Refresh Dashboard and Status", `<select name="seconds">`+opts.String()+`</select>`)+
			formActions(`<button type="submit">Save</button><span class="cell-detail">Saved for your own account. Pages already open change when they are reloaded.</span>`)))
}

func (s *Server) handleRefreshSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	u := s.currentUser(r)
	if u == nil {
		redirectTo(w, r, "/login")
		return
	}
	n, err := strconv.Atoi(r.FormValue("seconds"))
	if err != nil || !slices.Contains(refreshChoices, n) {
		s.saved(w, r, errors.New("choose one of the refresh intervals"), "")
		return
	}
	s.saved(w, r, s.store.SetWebRefresh(u.ID, n), "/settings")
}
