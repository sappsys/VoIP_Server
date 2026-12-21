package pbx

import (
	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

func (s *Server) setDND(ext string, on bool) error {
	if err := s.updateExtension(ext, func(e *config.Extension) { e.DND = on }); err != nil {
		return err
	}
	s.presence.NotifyExtension(ext)
	return nil
}

func (s *Server) handleDND(in *diago.DialogServerSession, from string, on bool) {
	if err := s.setDND(from, on); err != nil {
		s.log.Warn("set dnd", "ext", from, "on", on, "error", err)
		_ = in.Respond(sip.StatusInternalServerError, "Error", nil)
		return
	}
	s.log.Info("dnd updated", "extension", from, "on", on)
	s.confirm(in)
}

// filterDND returns the members that accept calls.
func (s *Server) filterDND(members []string) []string {
	exts := s.extensions()
	out := make([]string, 0, len(members))
	for _, m := range members {
		if e, ok := exts[m]; ok && e.DND {
			continue
		}
		out = append(out, m)
	}
	return out
}
