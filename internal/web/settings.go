package web

import (
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/call"
)

// maxMOHUpload is about ten minutes of CD-quality stereo.
const maxMOHUpload = 100 << 20

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	body := pageHeader("Settings", "How these pages look and refresh, call recording, alerts, and the music callers hear on hold.") +
		lookPanel(s.look(r)) + refreshPanel(s.refreshSeconds(r))
	head := ""
	if s.isAdmin(r) {
		body += s.optionPanels() + s.mohPanels()
		head = playlistScript
	}
	s.renderWithHead(w, r, body, head)
}

func (s *Server) mohDir() string {
	dir := s.config().Server.MOHDir
	if dir == "" {
		dir = "assets/moh"
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(filepath.Dir(s.cfgPath), dir)
	}
	return dir
}

// mohFiles lists the WAV files of the hold music directory by name.
func (s *Server) mohFiles() ([]string, error) {
	entries, err := os.ReadDir(s.mohDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.EqualFold(filepath.Ext(e.Name()), ".wav") {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// mohPath is the path of a listed file. Only names from the list are accepted, so a
// request cannot reach other files.
func (s *Server) mohPath(name string) (string, error) {
	names, err := s.mohFiles()
	if err != nil {
		return "", err
	}
	if !slices.Contains(names, name) {
		return "", errors.New("there is no such music file")
	}
	return filepath.Join(s.mohDir(), name), nil
}

func (s *Server) mohPanels() string {
	files, err := s.mohFiles()
	var playlist []string
	var random bool
	if err == nil {
		playlist, random, err = call.MOHPlaylist(s.mohDir())
	}
	if err != nil {
		return panel("Music on hold", `<p class="error">`+html.EscapeString(err.Error())+`</p>`)
	}
	list := emptyState("No music files yet. Callers on hold hear a tone.")
	if len(files) > 0 {
		list = mohTable(s.mohDir(), files, playlist, random)
	}
	upload := panel("Add music", `<form class="form-stack" method="post" action="/settings/moh/upload" enctype="multipart/form-data">`+
		field("WAV file", `<input type="file" name="file" accept=".wav,audio/wav,audio/x-wav" required>`)+
		formActions(`<button type="submit">Upload</button><span class="cell-detail">16-bit PCM, mono or stereo, up to 100 MB. 8 kHz mono suits phones best. A new file goes at the end of the playlist.</span>`)+
		`</form>`)
	return panel("Music on hold", list) + upload
}

// orderControls move a row of the playlist. Their work is done by playlistScript.
const orderControls = `<div class="moh-order"><span class="moh-grip" title="Drag to move" aria-hidden="true"><svg viewBox="0 0 16 16"><path d="M5.5 3.5h.01M10.5 3.5h.01M5.5 8h.01M10.5 8h.01M5.5 12.5h.01M10.5 12.5h.01"/></svg></span>` +
	`<button type="button" data-move="up" title="Move up" aria-label="Move up"><svg viewBox="0 0 16 16"><path d="M8 13V3.5M3.8 7.5 8 3.3l4.2 4.2"/></svg></button>` +
	`<button type="button" data-move="down" title="Move down" aria-label="Move down"><svg viewBox="0 0 16 16"><path d="M8 3v9.5M3.8 8.5 8 12.7l4.2-4.2"/></svg></button>` +
	`<button type="button" data-move="top" title="Move to the top" aria-label="Move to the top"><svg viewBox="0 0 16 16"><path d="M3.5 2.5h9M8 13.5V6M3.8 10 8 5.8l4.2 4.2"/></svg></button></div>`

// playlistScript moves rows of the playlist, by button or by dragging the grip with a
// mouse or finger. While dragging, the other rows are moved around the dragged one: a
// row taken out of the page, even for a moment, would lose the pointer.
const playlistScript = `<script>
document.addEventListener("DOMContentLoaded", function () {
  var form = document.getElementById("moh-playlist");
  if (!form) { return; }
  var body = form.querySelector("tbody"), dragged = null;
  function changed() { document.getElementById("moh-unsaved").textContent = "Not saved yet"; }
  form.addEventListener("change", changed);
  body.addEventListener("click", function (e) {
    var b = e.target.closest("[data-move]");
    if (!b) { return; }
    var row = b.closest("tr"), to = b.dataset.move, prev = row.previousElementSibling, next = row.nextElementSibling;
    if (to === "down" ? !next : !prev) { return; }
    if (to === "up") { body.insertBefore(row, prev); }
    if (to === "down") { body.insertBefore(next, row); }
    if (to === "top") { body.insertBefore(row, body.firstElementChild); }
    b.focus({preventScroll: to !== "top"});
    changed();
  });
  body.addEventListener("pointerdown", function (e) {
    var grip = e.target.closest(".moh-grip");
    if (!grip || e.button !== 0 || dragged) { return; }
    e.preventDefault();
    dragged = grip.closest("tr");
    dragged.classList.add("dragging");
    grip.setPointerCapture(e.pointerId);
  });
  body.addEventListener("pointermove", function (e) {
    if (!dragged) { return; }
    if (e.clientY < 110) { window.scrollBy(0, -14); }
    if (e.clientY > window.innerHeight - 50) { window.scrollBy(0, 14); }
    function middle(row) { var r = row.getBoundingClientRect(); return r.top + r.height / 2; }
    var other;
    while ((other = dragged.previousElementSibling) && e.clientY < middle(other)) { dragged.after(other); changed(); }
    while ((other = dragged.nextElementSibling) && e.clientY > middle(other)) { dragged.before(other); changed(); }
  });
  function drop() {
    if (dragged) { dragged.classList.remove("dragging"); dragged = null; }
  }
  body.addEventListener("pointerup", drop);
  body.addEventListener("pointercancel", drop);
});
</script>`

func mohTable(dir string, files, playlist []string, random bool) string {
	all := len(playlist) == 0 // no playlist: every file plays, by name
	order := slices.Clone(playlist)
	for _, f := range files {
		if !slices.Contains(order, f) {
			order = append(order, f)
		}
	}
	var rows, deletes strings.Builder
	var total time.Duration
	playing := 0
	for i, name := range order {
		on := all || i < len(playlist)
		length, format := "—", ""
		info, err := call.InspectWAV(filepath.Join(dir, name))
		if err != nil {
			format = `<span class="badge badge-error">` + html.EscapeString(err.Error()) + `</span>`
		} else {
			length = trackLength(info.Duration)
			format = fmt.Sprintf("%g kHz %s", float64(info.SampleRate)/1000, map[int]string{1: "mono", 2: "stereo"}[info.Channels])
		}
		if on {
			playing++
			total += info.Duration
		}
		esc := html.EscapeString(name)
		link := "/settings/moh/file?name=" + url.QueryEscape(name)
		fmt.Fprintf(&rows, `<tr><td><input type="checkbox" name="play" value="%s" aria-label="Play %s"%s></td>`+
			`<td>`+orderControls+`</td><td>%s</td><td>%s</td><td class="cell-detail">%s</td><td><audio controls preload="none" src="%s"></audio></td>`+
			`<td><div class="row-actions"><a class="btn-secondary btn-sm" href="%s&amp;download=1">Download</a>`+
			`<button type="submit" form="moh-delete-%d" class="btn-danger btn-sm">Delete</button></div></td></tr>`,
			esc, esc, checkedAttr(on), esc, length, format, link, link, i)
		// Forms cannot be nested, so the delete forms stand beside the playlist form.
		fmt.Fprintf(&deletes, `<form id="moh-delete-%d" method="post" action="/settings/moh/delete" onsubmit="return confirm('Delete this music file?')">%s</form>`,
			i, hiddenField("name", name))
	}
	again := "the list starts again"
	if random {
		again = "they are shuffled again"
	}
	summary := fmt.Sprintf("%d of %d files play, %s in all, then %s.", playing, len(files), trackLength(total), again)
	return `<p class="status-meta">` + summary + ` Changes apply to the next caller put on hold.</p>` +
		`<form method="post" action="/settings/moh/playlist" autocomplete="off" id="moh-playlist">` +
		checkField("Random: play in a different order each time, whatever the order below", `<input type="checkbox" name="random" value="1"`+checkedAttr(random)+`>`) +
		`<div class="moh-table">` +
		dataTable(th("Play", "Order", "File", "Length", "Format", "Listen", "Actions"), rows.String()) + `</div>` +
		formActions(`<button type="submit">Save playlist</button><span class="cell-detail" id="moh-unsaved" role="status"></span><noscript>Changing the order needs JavaScript.</noscript>`) + `</form>` + deletes.String()
}

func trackLength(d time.Duration) string {
	sec := int(d.Round(time.Second).Seconds())
	if sec >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

func (s *Server) handleMOHPlaylist(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.mohMu.Lock()
	defer s.mohMu.Unlock()
	if err := r.ParseForm(); err != nil {
		s.saved(w, r, err, "")
		return
	}
	files, err := s.mohFiles()
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
	// The page sends the files in the order of its rows.
	var names []string
	for _, name := range r.PostForm["play"] {
		if slices.Contains(files, name) && !slices.Contains(names, name) { // one may be deleted meanwhile
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		s.saved(w, r, errors.New("choose at least one file to play"), "")
		return
	}
	s.saved(w, r, call.SaveMOHPlaylist(s.mohDir(), names, r.PostForm.Get("random") == "1"), "/settings")
}

// mohFileName makes an uploaded file's name safe to store and to list.
func mohFileName(name string) (string, error) {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	ext := filepath.Ext(name)
	if !strings.EqualFold(ext, ".wav") {
		return "", errors.New("choose a .wav file")
	}
	stem := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" ._-()", r) {
			return r
		}
		return '_'
	}, strings.TrimSuffix(name, ext))
	stem = strings.Trim(stem, " .")
	if stem == "" {
		return "", errors.New("the file needs a name")
	}
	if len(stem) > 100 {
		stem = stem[:100]
	}
	return stem + ".wav", nil
}

func (s *Server) handleMOHUpload(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.saved(w, r, s.receiveMOH(w, r), "/settings")
}

// receiveMOH stores an uploaded file. It is written beside the others under a name that
// is never played, and takes its place only once it has proved to be playable.
func (s *Server) receiveMOH(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxMOHUpload+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		return errors.New("choose a file to upload")
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			return errors.New("choose a file to upload")
		}
		if part.FormName() != "file" || part.FileName() == "" {
			continue
		}
		name, err := mohFileName(part.FileName())
		if err != nil {
			return err
		}
		dir := s.mohDir()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(dir, ".upload-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		n, err := io.Copy(tmp, part)
		if err == nil {
			err = tmp.Chmod(0o644)
		}
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		var tooBig *http.MaxBytesError
		if n > maxMOHUpload || errors.As(err, &tooBig) {
			return errors.New("the file is larger than 100 MB")
		}
		if err != nil {
			return err
		}
		if _, err := call.InspectWAV(tmp.Name()); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return s.addMOH(tmp.Name(), name)
	}
}

func (s *Server) addMOH(tmp, name string) error {
	s.mohMu.Lock()
	defer s.mohMu.Unlock()
	files, err := s.mohFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		if strings.EqualFold(f, name) {
			return fmt.Errorf("there is already a file called %s; delete it first or rename yours", f)
		}
	}
	playlist, random, err := call.MOHPlaylist(s.mohDir())
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(s.mohDir(), name)); err != nil {
		return err
	}
	if len(playlist) == 0 {
		return nil // everything plays, this one too
	}
	return call.SaveMOHPlaylist(s.mohDir(), append(playlist, name), random)
}

func (s *Server) handleMOHDelete(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) || !s.requireAdmin(w, r) {
		return
	}
	s.mohMu.Lock()
	defer s.mohMu.Unlock()
	path, err := s.mohPath(r.FormValue("name"))
	if err != nil {
		s.saved(w, r, err, "")
		return
	}
	playlist, _, err := call.MOHPlaylist(s.mohDir())
	if err == nil && len(playlist) == 1 && playlist[0] == filepath.Base(path) {
		if files, _ := s.mohFiles(); len(files) > 1 {
			// Without it the files that were switched off would all play.
			err = errors.New("this is the only file in the playlist; choose another one to play first")
		}
	}
	if err == nil {
		err = os.Remove(path)
	}
	s.saved(w, r, err, "/settings")
}

func (s *Server) handleMOHFile(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	path, err := s.mohPath(r.URL.Query().Get("name"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "the file cannot be read", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "the file cannot be read", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(path)}))
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}
