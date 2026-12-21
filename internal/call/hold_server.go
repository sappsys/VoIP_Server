package call

import (
	"context"
	"log/slog"
	"time"

	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
)

// StopBridge tears down active RTP bridging between call legs.
func (ac *ActiveCall) StopBridge() {
	if ac == nil {
		return
	}
	ac.holdMu.Lock()
	defer ac.holdMu.Unlock()
	ac.stopBridgeLocked()
}

// setBridgeStop stores the bridge teardown func under the hold lock so it is
// visible to concurrent hold detection goroutines.
func (ac *ActiveCall) setBridgeStop(stop func() error, stats *audiobridge.RelayStats) {
	if ac == nil {
		return
	}
	ac.holdMu.Lock()
	ac.bridgeStop = stop
	ac.relayStats = stats
	ac.holdMu.Unlock()
}

// HoldRemoteWithMOH stops the bridge and plays hold music to the party that is not
// the holder (attended transfer arming, park, etc.). Nothing changes if the holder's
// phone already holds the call: the other party is hearing music then.
func (ac *ActiveCall) HoldRemoteWithMOH(ctx context.Context, holderExt, mohDir string, log *slog.Logger) {
	if ac == nil {
		return
	}
	ac.waitHoldSettled(3 * time.Second)
	ac.holdMu.Lock()
	defer ac.holdMu.Unlock()
	if ac.HoldActive && ac.HolderExt == holderExt && ac.holdPlayer != nil {
		return
	}

	ac.stopBridgeLocked()
	ac.stopHoldPlaybackLocked()

	holdCtx, cancel := context.WithCancel(ctx)
	ac.holdCancel = cancel
	player := &holdPlayer{}
	ac.holdPlayer = player

	held := ac.In
	if holderExt == ac.CallerExt {
		held = ac.Out
	}
	if held != nil {
		startSessionMediaRTP(held)
		resetDialogLegRTP(held)
		player.goMOH(holdCtx, dialogContext(held), mohDir, log, held, mohPlaybackCreate(held))
	}

	ac.HoldActive = true
	ac.HolderExt = holderExt
	if log != nil {
		log.Info("remote party on hold with moh", "holder", holderExt, "caller", ac.CallerExt, "callee", ac.CalleeExt)
	}
}

func (ac *ActiveCall) stopBridgeLocked() {
	if ac.bridgeStop != nil {
		stop := ac.bridgeStop
		ac.bridgeStop = nil
		ac.relayStats = nil
		_ = stop()
	}
}

func (ac *ActiveCall) stopHoldPlaybackLocked() {
	if ac.holdCancel != nil {
		ac.holdCancel()
		ac.holdCancel = nil
	}
	if ac.holdPlayer != nil {
		ac.holdPlayer.stopAndWait()
		ac.holdPlayer = nil
	}
}
