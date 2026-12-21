// Package hunt rings the members of a group until one answers.
package hunt

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/registrar"
)

// ErrNoAnswer means no member took the call.
var ErrNoAnswer = errors.New("no hunt group member answered")

const defaultRingTimeout = 20 * time.Second

type Handler struct {
	Reg *registrar.Registrar
	Log *slog.Logger
}

func NewHandler(reg *registrar.Registrar, log *slog.Logger) *Handler {
	return &Handler{Reg: reg, Log: log}
}

// Group is what to ring and how.
type Group struct {
	Members  []string
	Strategy string // "sequential", anything else rings all members at once
	// RingTimeout applies to the whole group if it rings at once, and to each
	// member if it rings in turn.
	RingTimeout time.Duration
}

type result struct {
	leg *diago.DialogClientSession
	ext string
	err error
}

// Dial rings the group and returns the answered leg and the member it belongs to.
// It returns early if every member refuses; legs of other members are cancelled.
func (h *Handler) Dial(ctx context.Context, dg call.Dialer, g Group, opts call.ConnectOpts, onResponse func(*sip.Response) error) (*diago.DialogClientSession, string, error) {
	if g.RingTimeout <= 0 {
		g.RingTimeout = defaultRingTimeout
	}
	if g.Strategy == "sequential" {
		for _, ext := range g.Members {
			r := h.ring(ctx, dg, ext, g.RingTimeout, opts, onResponse)
			if r.err == nil {
				return r.leg, r.ext, nil
			}
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
		}
		return nil, "", ErrNoAnswer
	}

	ringCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan result, len(g.Members))
	for _, ext := range g.Members {
		go func() { results <- h.ring(ringCtx, dg, ext, g.RingTimeout, opts, onResponse) }()
	}
	for pending := len(g.Members); pending > 0; pending-- {
		r := <-results
		if r.err != nil {
			continue
		}
		cancel()
		// Two members may pick up at the same moment; only the first gets the call.
		go func(n int) {
			for ; n > 0; n-- {
				if late := <-results; late.err == nil {
					call.EndLeg(late.leg, h.Log)
					_ = late.leg.Close()
				}
			}
		}(pending - 1)
		return r.leg, r.ext, nil
	}
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	return nil, "", ErrNoAnswer
}

func (h *Handler) ring(ctx context.Context, dg call.Dialer, ext string, timeout time.Duration, opts call.ConnectOpts, onResponse func(*sip.Response) error) result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	opts.CalleeExt = ext
	leg, err := call.InviteExtension(ctx, dg, h.Reg, ext, opts, diago.InviteOptions{
		Headers:    opts.Headers,
		OnResponse: onResponse,
	}, nil)
	if err != nil && h.Log != nil {
		h.Log.Debug("hunt member not connected", "member", ext, "error", err)
	}
	return result{leg, ext, err}
}
