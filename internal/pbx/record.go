package pbx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/recording"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// recordingSound tells both parties that the call is recorded.
const recordingSound = "this-call-may-be-monitored-or-recorded.wav"

// activeRecording is a recording being made.
type activeRecording struct {
	w    *recording.Writer
	info store.Recording
}

func dirOf(path string) string { return filepath.Dir(path) }

// callAnswered starts the recording of calls that are always recorded. The parties
// cannot hear each other yet.
func (s *Server) callAnswered(ac *call.ActiveCall) {
	exts := s.extensions()
	for _, ext := range []string{ac.CallerExt, ac.CalleeExt} {
		e := exts[ext]
		if e == nil {
			continue
		}
		if e.RecordCalls == "all" || e.RecordCalls == "outside" && ac.Trunk != "" {
			s.startRecording(ac, ext, s.bridge.AnnounceBoth)
			return
		}
	}
}

// startRecording records a call from now on, after telling both parties unless that
// is switched off. Without the announcement nothing is recorded.
func (s *Server) startRecording(ac *call.ActiveCall, by string, announce func(*call.ActiveCall, string) error) {
	o, err := s.store.Options()
	if err == nil && o.AnnounceRecording {
		err = announce(ac, s.soundPath(recordingSound))
	}
	if err != nil {
		if !errors.Is(err, call.ErrCallGone) {
			s.log.Warn("call not recorded", "caller", ac.CallerExt, "callee", ac.CalleeExt, "error", err)
		}
		return
	}
	if err := os.MkdirAll(s.audio().RecordingRoot(), 0o700); err != nil {
		s.log.Error("call not recorded", "error", err)
		return
	}
	now := time.Now()
	file := fmt.Sprintf("%s-%09d.wav", now.UTC().Format("20060102-150405"), now.Nanosecond())
	w, err := recording.Create(s.audio().Recording(file))
	if err != nil {
		s.log.Error("call not recorded", "error", err)
		return
	}
	r := &activeRecording{w: w, info: store.Recording{
		Caller: ac.CallerExt, Callee: ac.CalleeExt, TrunkName: ac.Trunk, StartedAt: now, File: file,
	}}
	if v, ok := s.callLogs.Load(ac.SessionID); ok {
		r.info.CallLogID = v.(*callLog).id.Load()
	}
	s.recordings.Store(w, r)
	if !ac.StartRecording(w) {
		s.recordings.Delete(w)
		w.Discard()
		return
	}
	s.log.Info("recording started", "caller", ac.CallerExt, "callee", ac.CalleeExt, "by", by)
}

// callEnded saves the recording of a call that is over.
func (s *Server) callEnded(ac *call.ActiveCall) { s.saveRecording(ac.StopRecording()) }

func (s *Server) saveRecording(w *recording.Writer) {
	if w == nil {
		return
	}
	v, ok := s.recordings.LoadAndDelete(w)
	if !ok {
		w.Discard()
		return
	}
	r := v.(*activeRecording)
	length, err := w.Close()
	if err == nil && length < minMessage {
		w.Discard()
		return
	}
	if err == nil {
		r.info.Seconds = int(length.Round(time.Second) / time.Second)
		err = s.store.AddRecording(r.info)
	}
	if err != nil {
		s.log.Error("recording not saved", "file", r.info.File, "error", err)
		return
	}
	s.log.Info("recording saved", "caller", r.info.Caller, "callee", r.info.Callee, "length", length.Round(time.Second).String())
}

// toggleRecording is the record code keyed during a call.
func (s *Server) toggleRecording(ac *call.ActiveCall, ext string) {
	if w := ac.StopRecording(); w != nil {
		s.log.Info("recording stopped", "by", ext)
		s.saveRecording(w)
		return
	}
	s.startRecording(ac, ext, s.bridge.InterruptWith)
}

// DeleteRecording deletes a recorded call.
func (s *Server) DeleteRecording(id int64) error {
	r, err := s.store.GetRecording(id)
	if err != nil {
		return err
	}
	if r == nil {
		return errors.New("that recording no longer exists")
	}
	return s.deleteRecording(*r)
}

func (s *Server) deleteRecording(r store.Recording) error {
	if err := os.Remove(s.audio().Recording(r.File)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return s.store.DeleteRecording(r.ID)
}

// expireRecordings deletes recordings that are older than the settings allow.
func (s *Server) expireRecordings() {
	o, err := s.store.Options()
	if err != nil || o.RecordingDays <= 0 {
		return
	}
	old, err := s.store.RecordingsBefore(time.Now().AddDate(0, 0, -o.RecordingDays))
	if err != nil {
		s.log.Warn("expired recordings", "error", err)
		return
	}
	for _, r := range old {
		if err := s.deleteRecording(r); err != nil {
			s.log.Warn("expired recording not deleted", "file", r.File, "error", err)
		}
	}
	if len(old) > 0 {
		s.log.Info("expired recordings deleted", "count", len(old), "days", o.RecordingDays)
	}
}

// removeUnfinished deletes audio files that were being written when the PBX was
// stopped the hard way. They have no header and are in no list.
func (s *Server) removeUnfinished() {
	a := s.audio()
	for _, root := range []string{a.VoicemailRoot(), a.RecordingRoot(), a.MenuRoot()} {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(path, ".part") {
				s.log.Warn("unfinished recording deleted", "file", path)
				_ = os.Remove(path)
			}
			return nil
		})
	}
}
