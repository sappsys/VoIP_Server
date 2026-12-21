// Package paging broadcasts a caller's voice to a group of phones.
package paging

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/emiago/diago"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
	"github.com/sappsys/VoIP_Server/internal/registrar"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// ErrNobody means no phone could be paged; the caller is still connected.
var ErrNobody = errors.New("no phone answered the page")

type Handler struct {
	Reg *registrar.Registrar
	Log *slog.Logger
}

func NewHandler(reg *registrar.Registrar, log *slog.Logger) *Handler {
	return &Handler{Reg: reg, Log: log}
}

// Page answers the caller and broadcasts until the caller or every phone is gone.
func (h *Handler) Page(ctx context.Context, dg call.Dialer, in *diago.DialogServerSession, group *store.PagingGroup, members []string, opts call.ConnectOpts) error {
	_ = in.Trying()
	if err := call.AnswerSession(in); err != nil {
		return err
	}
	if group.Mode == "multicast" {
		return h.multicast(ctx, in, group.MulticastAddress, opts.ExternalIP)
	}
	return h.unicast(ctx, dg, in, members, opts)
}

// unicast calls all members at once with auto-answer headers. Each one hears the
// page from the moment it answers, so a slow phone does not hold up the others.
func (h *Handler) unicast(ctx context.Context, dg call.Dialer, in *diago.DialogServerSession, members []string, opts call.ConnectOpts) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	opts.Headers = append(call.IntercomHeaders(), opts.Headers...)

	var out audiobridge.Fanout
	var wg sync.WaitGroup
	var mu sync.Mutex
	answered := 0
	for _, ext := range members {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dialCtx, stop := context.WithTimeout(ctx, call.DialTimeout(opts.DialTimeoutSeconds))
			defer stop()
			leg, err := call.InviteExtension(dialCtx, dg, h.Reg, ext, opts, diago.InviteOptions{Headers: opts.Headers}, nil)
			if err != nil {
				if h.Log != nil {
					h.Log.Debug("page: phone not connected", "member", ext, "error", err)
				}
				return
			}
			defer leg.Close()
			defer call.EndLeg(leg, h.Log)
			remove, err := out.Add(leg)
			if err != nil {
				if h.Log != nil {
					h.Log.Warn("page: phone skipped", "member", ext, "error", err)
				}
				return
			}
			defer remove()
			mu.Lock()
			answered++
			mu.Unlock()
			select {
			case <-ctx.Done():
			case <-leg.Context().Done():
			}
		}()
	}
	go func() {
		wg.Wait()
		cancel() // everyone has left
	}()

	// Reading blocks while the caller's phone sends nothing, so it must not be what
	// this call waits for.
	go func() {
		_ = audiobridge.ReadLegPCM(ctx, in, out.Write)
		cancel()
	}()
	<-ctx.Done()
	callerGone := in.Context().Err() != nil
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if answered == 0 && !callerGone {
		return ErrNobody
	}
	return nil
}
