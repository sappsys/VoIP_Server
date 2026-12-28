package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"time"

	"github.com/sappsys/VoIP_Server/internal/update"
	"github.com/sappsys/VoIP_Server/internal/version"
)

// installTimeout covers downloading, checking and trying out a release.
const installTimeout = 10 * time.Minute

// restartDelay lets the page that says so reach the browser before the PBX stops.
const restartDelay = time.Second

// SetUpdates gives the web admin what it needs to check for and install releases:
// the checker, the path of the running program, and how to restart into a new one
// (nil: the administrator restarts the service).
func (s *Server) SetUpdates(c *update.Checker, exe string, restart func()) {
	s.updates, s.exe, s.restart = c, exe, restart
}

// updatePanel says whether a newer release is published, and offers to install it.
func (s *Server) updatePanel() string {
	head := `<p>Running <strong>` + html.EscapeString(version.Version) + `</strong>.</p>`
	if s.updates == nil {
		return `<div id="update">` + panel("Update", head+`<p class="cell-detail">Updates cannot be checked from here.</p>`) + `</div>`
	}
	last := s.updates.Last()
	var b string
	switch {
	case last.Checked.IsZero():
		b = `<p>Not checked yet: the PBX checks a minute after it starts, then once a day.</p>`
	case last.Err != "":
		b = `<p class="error">The check failed: ` + html.EscapeString(last.Err) + `</p>`
	case last.Newer:
		active := 0
		if s.pbx != nil {
			active = s.statusReport().ActiveCallCount
		}
		calls := "No calls are in progress."
		if active == 1 {
			calls = "1 call is in progress: it will be cut off."
		} else if active > 1 {
			calls = fmt.Sprintf("%d calls are in progress: they will be cut off.", active)
		}
		tag := html.EscapeString(last.Latest.Tag)
		b = `<p class="badge badge-warn">` + tag + ` is available</p>` +
			fmt.Sprintf(`<p>See what is new in the <a href="%s" target="_blank" rel="noopener">release notes</a>. Installing downloads %s for this system, checks it against the release's checksums, and restarts the PBX: phones re-register by themselves within a few seconds. Download a backup first. %s</p>`,
				html.EscapeString(last.Latest.URL), tag, html.EscapeString(calls))
		if s.exe == "" {
			b += `<p class="error">The location of the running program is not known, so it cannot be replaced from here.</p>`
		} else {
			b += actionForm("/backup/update/install", "", "Download and install "+last.Latest.Tag,
				"Install "+last.Latest.Tag+" and restart the PBX? "+calls, "tag", last.Latest.Tag)
		}
	case update.Newer(version.Version, last.Latest.Tag):
		b = `<p>This version is newer than the latest release, ` + html.EscapeString(last.Latest.Tag) + `.</p>`
	default:
		b = `<p class="badge badge-online">Up to date</p><p>` + html.EscapeString(last.Latest.Tag) + ` is the latest release.</p>`
	}
	if !last.Checked.IsZero() {
		b += `<p class="cell-detail">Checked ` + last.Checked.Format("2 Jan 2006 15:04") + `; the PBX checks once a day.</p>`
	}
	b += `<div class="form-actions">` + actionForm("/backup/update/check", "btn-secondary", "Check now", "") + `</div>`
	return `<div id="update">` + panel("Update", head+b) + `</div>`
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	if s.updates == nil {
		s.saved(w, r, errors.New("updates cannot be checked from here"), "")
		return
	}
	res := s.updates.Check(r.Context())
	if s.log != nil {
		s.log.Info("update check", "running", version.Version, "newer", res.Newer, "error", res.Err, "by", s.userName(r))
	}
	redirectTo(w, r, "/backup#update")
}

func (s *Server) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	if s.updates == nil || s.exe == "" {
		s.saved(w, r, errors.New("updates cannot be installed from here"), "")
		return
	}
	last := s.updates.Last()
	// Only what the page offered: a newer release, and the one it named.
	if !last.Newer || last.Latest == nil || r.FormValue("tag") != last.Latest.Tag {
		s.saved(w, r, errors.New("that release is not on offer any more: check again"), "")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
	defer cancel()
	if err := s.updates.Install(ctx, last.Latest, s.exe); err != nil {
		if s.log != nil {
			s.log.Warn("update not installed", "release", last.Latest.Tag, "error", err)
		}
		s.saved(w, r, fmt.Errorf("%s was not installed: %w", last.Latest.Tag, err), "")
		return
	}
	if s.log != nil {
		s.log.Info("update installed", "from", version.Version, "to", last.Latest.Tag, "by", s.userName(r))
	}
	tag := html.EscapeString(last.Latest.Tag)
	if s.restart == nil {
		s.render(w, r, pageHeader("Update installed", tag+" is installed. Restart the PBX service to start using it; the previous program is kept next to it, ending in <code>.previous</code>."))
		return
	}
	s.renderWithHead(w, r, pageHeader("Update installed", tag+" is installed and the PBX is restarting. This page goes back to <a href=\"/backup#update\">Backup/Update</a> in 15 seconds; you may have to sign in again. The previous program is kept next to the new one, ending in <code>.previous</code>."),
		`<meta http-equiv="refresh" content="15;url=/backup#update">`)
	go func() {
		time.Sleep(restartDelay)
		s.restart()
	}()
}

// updateNotice tells the Dashboard that a newer release is published.
func (s *Server) updateNotice(admin bool) string {
	if s.updates == nil {
		return ""
	}
	last := s.updates.Last()
	if !last.Newer || last.Latest == nil {
		return ""
	}
	text := `An update is available: ` + html.EscapeString(last.Latest.Tag) + ` (running ` + html.EscapeString(version.Version) + `).`
	if admin {
		text += ` <a href="/backup#update">Install it on Backup/Update</a>`
	} else {
		text += ` An administrator can install it.`
	}
	return `<p class="badge badge-warn alert-banner update-notice" role="status">` + text + `</p>`
}
