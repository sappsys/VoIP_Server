package pbx

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/router"
)

// updateExtension changes the settings of an extension, in its file and at once.
func (s *Server) updateExtension(ext string, change func(*config.Extension)) error {
	s.cfgMu.Lock()
	old, ok := s.exts[ext]
	if !ok {
		s.cfgMu.Unlock()
		return fmt.Errorf("unknown extension %s", ext)
	}
	e := *old
	change(&e)
	if err := config.SaveExtension(s.extDir, &e); err != nil {
		s.cfgMu.Unlock()
		return err
	}
	exts := maps.Clone(s.exts)
	exts[ext] = &e
	s.cfgMu.Unlock()
	s.ReloadExtensions(exts)
	return nil
}

// handleForward runs the star codes that switch forwarding on and off.
func (s *Server) handleForward(ctx context.Context, in *diago.DialogServerSession, ext string, route router.Route) {
	number := strings.TrimSuffix(route.Target, "#")
	if number != "" {
		if err := s.CheckDestination(number, s.extensions()[ext]); err != nil {
			s.log.Info("forwarding refused", "extension", ext, "to", number, "error", err)
			s.answerWith(ctx, in, "option-is-invalid.wav")
			return
		}
	}
	err := s.updateExtension(ext, func(e *config.Extension) {
		switch route.Kind {
		case router.KindForwardAlways:
			e.ForwardAlways = number
		case router.KindForwardBusy:
			e.ForwardBusy = number
		case router.KindForwardNoAnswer:
			e.ForwardNoAnswer = number
		case router.KindForwardOffline:
			e.ForwardOffline = number
		case router.KindForwardCancel:
			e.ForwardAlways, e.ForwardBusy, e.ForwardNoAnswer, e.ForwardOffline = "", "", "", ""
		}
	})
	if err != nil {
		s.log.Warn("set forwarding", "extension", ext, "error", err)
		s.answerWith(ctx, in, "an-error-has-occurred.wav")
		return
	}
	s.log.Info("forwarding changed", "extension", ext, "code", route.Kind.String(), "to", number)
	if number == "" {
		s.answerWith(ctx, in, "call-fwd-cancelled.wav")
		return
	}
	s.answerWith(ctx, in, append(append([]string{"call-forwarding.wav"}, digitClips(number)...), "activated.wav")...)
}

// answerWith answers a call, plays prompts from the sounds directory and hangs up.
func (s *Server) answerWith(ctx context.Context, in *diago.DialogServerSession, sounds ...string) {
	if s.answer(ctx, in) == nil {
		call.PlayPrompts(ctx, in, s.log, s.sounds(sounds...)...)
	}
	call.EndLeg(in, s.log)
}
