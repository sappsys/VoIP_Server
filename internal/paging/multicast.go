package paging

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/emiago/diago"
	diagomedia "github.com/emiago/diago/media"
	"github.com/sappsys/VoIP_Server/internal/call"
	"github.com/sappsys/VoIP_Server/internal/media/audiobridge"
	"github.com/sappsys/VoIP_Server/internal/media/pcmcodec"
	"github.com/sappsys/VoIP_Server/internal/store"
)

// DefaultMulticastPort is used when the group's address has no port.
const DefaultMulticastPort = 10000

// ParseMulticastAddress accepts "224.0.1.100:10000" or an address without port.
func ParseMulticastAddress(s string) (*net.UDPAddr, error) {
	host, portStr, err := net.SplitHostPort(s)
	port := DefaultMulticastPort
	if err != nil {
		host = s
	} else if port, err = strconv.Atoi(portStr); err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("multicast address %q: bad port", s)
	}
	ip := net.ParseIP(host).To4()
	if ip == nil || !ip.IsMulticast() {
		return nil, fmt.Errorf("multicast address %q: must be 224.0.0.0 to 239.255.255.255", s)
	}
	return &net.UDPAddr{IP: ip, Port: port}, nil
}

// multicast sends the caller's voice to a multicast group. Nothing is negotiated:
// the phones must be set to the group's address, channel and, for plain RTP, codec.
func (h *Handler) multicast(ctx context.Context, in *diago.DialogServerSession, group *store.PagingGroup, opts call.ConnectOpts) error {
	dst, err := ParseMulticastAddress(group.MulticastAddress)
	if err != nil {
		return err
	}
	// Binding to the PBX address makes the kernel use that interface.
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(opts.ExternalIP)})
	if err != nil {
		conn, err = net.ListenUDP("udp4", nil)
	}
	if err != nil {
		return err
	}
	defer conn.Close()

	codec := diagomedia.CodecAudioUlaw
	if group.Codec == store.PageCodecG722 {
		codec = diagomedia.CodecAudioG722
	}
	failed := false
	send := func(pkt []byte) {
		if _, err := conn.WriteToUDP(pkt, dst); err != nil && !failed && h.Log != nil {
			h.Log.Warn("multicast page: packet not sent", "address", dst.String(), "error", err)
			failed = true
		}
	}
	name := opts.CallerName
	if name == "" {
		name = in.FromUser()
	}
	format := FormatOf(group)
	out := format.sender(target{
		send: send, addr: dst, channel: group.Channel, codec: codec.PayloadType, caller: name,
		control: func(pkt []byte, port int) { _, _ = conn.WriteToUDP(pkt, &net.UDPAddr{IP: dst.IP, Port: port}) },
	})
	var frame bytes.Buffer
	enc, err := pcmcodec.NewPCMWriter(codec, &frame)
	if err != nil {
		return err
	}
	if h.Log != nil {
		h.Log.Info("multicast page", "address", dst.String(), "phones", format.Key, "channel", group.Channel, "codec", codec.Name, "from", in.FromUser())
	}

	voice := &pcmQueue{}
	callerGone, sent := make(chan struct{}), make(chan error, 1)
	prompt := &cue{answered: time.Now()}
	promptCtx, stopPrompt := context.WithCancel(ctx)
	var prompting sync.WaitGroup
	prompting.Add(1)
	go func() {
		defer prompting.Done()
		if err := prompt.play(promptCtx, in); err != nil && h.Log != nil {
			h.Log.Debug("page: no beep for the caller", "error", err)
		}
	}()
	go func() {
		sent <- broadcast(out, voice, callerGone, func() { prompt.phonesReady(time.Now()) }, func(pcm []int16) ([]byte, error) {
			frame.Reset()
			err := enc.WriteSamples(pcm)
			return frame.Bytes(), err
		})
	}()
	err = audiobridge.ReadLegPCM(ctx, in, func(pcm []int16) {
		prompt.voice(time.Now())
		voice.write(pcm)
	})
	stopPrompt()
	prompting.Wait()
	close(callerGone)
	return errors.Join(err, <-sent)
}
