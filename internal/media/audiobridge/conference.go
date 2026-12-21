package audiobridge

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
)

const conferenceFrameSamples = 160 // 20 ms at 8 kHz

// Fanout sends one source to any number of legs, which may come and go.
type Fanout struct {
	mu  sync.Mutex
	out map[*pcmcodec.PCMWriter]struct{}
}

// Add lets leg hear the source until remove is called.
func (f *Fanout) Add(leg SessionLeg) (remove func(), err error) {
	w, err := NewPCMLegWriter(leg)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.out == nil {
		f.out = make(map[*pcmcodec.PCMWriter]struct{})
	}
	f.out[w] = struct{}{}
	return func() {
		f.mu.Lock()
		delete(f.out, w)
		f.mu.Unlock()
	}, nil
}

// Write sends 8 kHz PCM to all legs. A leg that cannot be written to does not
// affect the others.
func (f *Fanout) Write(pcm []int16) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for w := range f.out {
		_ = w.WriteSamples(pcm)
	}
}

// NewPCMLegWriter encodes 8 kHz PCM to the leg's codec and sends it as RTP.
func NewPCMLegWriter(leg SessionLeg) (*pcmcodec.PCMWriter, error) {
	if leg == nil {
		return nil, fmt.Errorf("nil leg")
	}
	codec, ok := NegotiatedCodec(LegMediaSession(leg))
	if !ok || !CanTranscode(codec) {
		return nil, fmt.Errorf("codec %s not transcodable", codec.Name)
	}
	w, err := audioRelayWriter(leg, codec)
	if err != nil {
		return nil, err
	}
	return pcmcodec.NewPCMWriter(codec, w)
}

// ConferenceMixer mixes multiple legs in PCM with per-leg transcoding.
type ConferenceMixer struct {
	log  *slog.Logger
	mu   sync.Mutex
	legs map[string]*confLeg
	run  context.CancelFunc
	wg   sync.WaitGroup
}

type confLeg struct {
	id     string
	leg    SessionLeg
	pcmW   *pcmcodec.PCMWriter
	cancel context.CancelFunc
	in     *pcmJitterBuffer
}

func NewConferenceMixer(log *slog.Logger) *ConferenceMixer {
	return &ConferenceMixer{log: log, legs: make(map[string]*confLeg)}
}

func (m *ConferenceMixer) RemoveAll() {
	m.mu.Lock()
	legs := m.legs
	m.legs = make(map[string]*confLeg)
	cancel := m.run
	m.run = nil
	m.mu.Unlock()

	for _, l := range legs {
		if l.cancel != nil {
			l.cancel()
		}
		stopLegMedia(l.leg)
	}
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
	for _, l := range legs {
		resetLegMedia(l.leg)
	}
}

func resetLegMedia(leg SessionLeg) {
	clearSessionLegMedia(leg)
	if pw := rtpPacketWriterForLeg(leg); pw != nil {
		pw.ResetTimestamp()
	}
}

func (m *ConferenceMixer) Add(leg SessionLeg) error {
	if leg == nil {
		return fmt.Errorf("conference: nil leg")
	}
	id := legID(leg)
	pcmW, err := NewPCMLegWriter(leg)
	if err != nil {
		return fmt.Errorf("conference: %w", err)
	}

	readCtx, readCancel := context.WithCancel(context.Background())
	cl := &confLeg{
		id:     id,
		leg:    leg,
		pcmW:   pcmW,
		cancel: readCancel,
		in:     newPCMJitterBuffer(),
	}

	m.mu.Lock()
	if _, exists := m.legs[id]; exists {
		m.mu.Unlock()
		readCancel()
		return nil
	}
	m.legs[id] = cl
	if len(m.legs) >= 2 && m.run == nil {
		mixCtx, mixCancel := context.WithCancel(context.Background())
		m.run = mixCancel
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.mixLoop(mixCtx)
		}()
	}
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer readCancel()
		_ = ReadLegPCM(readCtx, leg, cl.in.push)
	}()
	return nil
}

func (m *ConferenceMixer) mixLoop(ctx context.Context) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	total := make([]int32, conferenceFrameSamples)
	out := make([]int16, conferenceFrameSamples)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		m.mu.Lock()
		legs := make([]*confLeg, 0, len(m.legs))
		for _, l := range m.legs {
			legs = append(legs, l)
		}
		m.mu.Unlock()

		// A participant with nothing buffered (muted, on hold, lost packets) adds
		// silence. Repeating its last frame would be heard as a buzz.
		clear(total)
		frames := make([][]int16, len(legs))
		for i, l := range legs {
			frames[i] = l.in.popFrame(conferenceFrameSamples)
			for j, s := range frames[i] {
				total[j] += int32(s)
			}
		}
		for i, l := range legs {
			for j := range out {
				v := total[j]
				if frames[i] != nil {
					v -= int32(frames[i][j]) // nobody hears themselves
				}
				out[j] = clip16(v)
			}
			if err := l.pcmW.WriteSamples(out); err != nil && m.log != nil && ctx.Err() == nil {
				m.log.Debug("conference mix write", "leg", l.id, "error", err)
			}
		}
	}
}

func clip16(v int32) int16 {
	return int16(max(math.MinInt16, min(math.MaxInt16, v)))
}

func legID(leg SessionLeg) string {
	switch s := leg.(type) {
	case interface{ Id() string }:
		return s.Id()
	default:
		return fmt.Sprintf("%p", leg)
	}
}
