package web

import (
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"

	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/config"
)

// maxGreetingUpload is about two minutes of CD-quality stereo.
const maxGreetingUpload = 20 << 20

func (s *Server) audio() config.AudioPaths { return s.config().AudioPaths(s.cfgDir()) }

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func player(src string) string {
	return fmt.Sprintf(`<audio controls preload="none" src="%s"></audio>`, html.EscapeString(src))
}

// serveWAV sends an audio file. The browser may not keep it: these are private calls.
func serveWAV(w http.ResponseWriter, r *http.Request, path, name string) {
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "the audio file is missing", http.StatusNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.Error(w, "the audio file cannot be read", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// limitUpload has to come before the first use of a form with a greeting.
func limitUpload(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxGreetingUpload+1<<20)
	err := r.ParseMultipartForm(4 << 20)
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return errors.New("the file is larger than 20 MB")
	case err != nil:
		return errors.New("choose a file to upload")
	}
	return nil
}

// receiveGreeting puts an uploaded WAV file in place once it proved to be playable.
func receiveGreeting(r *http.Request, dest string) error {
	src, _, err := r.FormFile("file")
	if err != nil {
		return errors.New("choose a file to upload")
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, src)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	info, err := call.InspectWAV(tmp.Name())
	if err != nil {
		return err
	}
	if info.Duration.Minutes() > 5 {
		return errors.New("the greeting is longer than 5 minutes")
	}
	return os.Rename(tmp.Name(), dest)
}

// greetingForms are the ways to change a greeting: record it from a phone, upload it,
// delete it. path is the common part of their addresses; hidden says which greeting.
func (s *Server) greetingForms(path, phone, name, value string, exists bool, without string) string {
	esc := html.EscapeString(value)
	now := emptyState(without)
	if exists {
		now = `<div class="greeting">` + player(path+"/file?"+name+"="+value) +
			actionForm(path+"/delete", "btn-danger", "Delete greeting", "Delete this greeting?", name, value) + `</div>`
	}
	return now +
		`<form class="form-stack greeting-form" method="post" action="` + path + `/record">` + hiddenField(name, value) +
		field("Record with the phone of extension", fmt.Sprintf(`<input name="phone" required placeholder="101"%s>`, valAttr(phone))) +
		formActions(`<button type="submit" class="btn-secondary">Ring the phone</button><span class="cell-detail">Answer it, speak after the beep and press #. The greeting is then played back.</span>`) + `</form>` +
		`<form class="form-stack greeting-form" method="post" action="` + path + `/upload" enctype="multipart/form-data">` +
		`<input type="hidden" name="` + name + `" value="` + esc + `">` +
		field("Or upload a WAV file", `<input type="file" name="file" accept=".wav,audio/wav,audio/x-wav" required>`) +
		formActions(`<button type="submit" class="btn-secondary">Upload</button><span class="cell-detail">16-bit PCM, up to 5 minutes and 20 MB.</span>`) + `</form>`
}

// recordFrom rings a phone to record a greeting.
func (s *Server) recordFrom(r *http.Request, dest string) error {
	if s.pbx == nil {
		return errNoPBX
	}
	return s.pbx.RecordGreeting(r.FormValue("phone"), dest)
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
