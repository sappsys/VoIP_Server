package pbx

import (
	"context"
	"time"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/router"
	"github.com/sappsys/VoIP_Server/internal/store"
)

const (
	// menuRounds is how often a menu is repeated for a caller who does nothing.
	menuRounds = 3
	// directDialPause separates "1" for the first option from "101".
	directDialPause = 2 * time.Second
)

// runAttendant answers with a menu and connects the caller to what they choose.
func (s *Server) runAttendant(ctx context.Context, in *diago.DialogServerSession, a store.Attendant, d delivery) error {
	_ = s.calls.SetCallee(in.ID, a.Number, nil)
	if err := s.answer(ctx, in); err != nil {
		return err
	}
	greeting := s.audio().MenuGreeting(a.Number)
	if !fileExists(greeting) {
		s.log.Warn("menu has no greeting", "menu", a.Number)
		greeting = s.soundPath("enter-ext-of-person.wav")
	}
	choices := len(a.Keys) > 0 || a.DirectDial
	wait := time.Duration(a.TimeoutSeconds) * time.Second
	if !choices { // only an announcement
		wait = time.Millisecond
	}
	done := func(keys string) bool {
		return !a.DirectDial || len(keys) >= 3 || keys[0] < '1' || keys[0] > '5'
	}

	var before []string
	for range menuRounds {
		keys := call.AskKeys(ctx, in, append(before, greeting), call.KeyOpts{First: wait, Next: directDialPause, Done: done}, s.log)
		before = nil
		if ctx.Err() != nil {
			return call.ErrCallerGone
		}
		if keys == "" {
			if a.TimeoutTarget != "" || !choices {
				break
			}
			continue
		}
		number := a.Keys[keys]
		if number == "" && a.DirectDial && s.directDial(keys) {
			number = keys
		}
		if number != "" {
			s.log.Info("menu choice", "menu", a.Number, "from", d.opts.CallerExt, "keys", keys, "to", number)
			d.via = nil // the caller has chosen: going back to a menu is no loop
			return s.deliver(ctx, in, number, d)
		}
		if choices {
			before = s.sounds("option-is-invalid.wav")
		}
	}
	if a.TimeoutTarget != "" {
		return s.deliver(ctx, in, a.TimeoutTarget, d)
	}
	if choices {
		call.PlayPrompts(ctx, in, s.log, s.sounds("goodbye.wav")...)
	}
	call.EndLeg(in, s.log)
	return nil
}

// directDial reports whether callers of a menu may dial a number themselves. That is
// only what rings inside: never a trunk or a star code.
func (s *Server) directDial(number string) bool {
	switch router.RouteDial(number, s.codes()).Kind {
	case router.KindExtension:
		e := s.extensions()[number]
		return e != nil && e.Enabled
	case router.KindHunt:
		g, err := s.store.GetHuntGroupByNumber(number)
		return err == nil && g != nil && g.Enabled
	}
	return false
}
