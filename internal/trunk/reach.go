package trunk

import (
	"context"
	"net"
	"slices"
	"strconv"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo/sip"
	"github.com/sappsys/VoIP_Server/internal/config"
)

// serverAddrs returns every address of a trunk server as host:port, or its name if
// it cannot be resolved here (sipgo then tries SRV).
func (h *Handler) serverAddrs(ctx context.Context, server string) []string {
	uri := parseTrunkURI(server, "")
	port := strconv.Itoa(uri.Port)
	var v4, all []string
	for _, a := range h.resolve(ctx, uri.Host) {
		ip := net.ParseIP(a)
		if ip == nil {
			continue
		}
		addr := net.JoinHostPort(a, port)
		all = append(all, addr)
		if ip.To4() != nil {
			v4 = append(v4, addr)
		}
	}
	switch {
	case len(v4) > 0:
		return v4
	case len(all) > 0:
		return all
	}
	return []string{net.JoinHostPort(uri.Host, port)}
}

// serverAddr returns the one address of a trunk server that requests go to. A name
// may stand for several servers, and DNS hands them out in turn: the answer to an
// authentication challenge must reach the server that issued it, or it is refused.
func (h *Handler) serverAddr(ctx context.Context, server string) string {
	addrs := h.serverAddrs(ctx, server)
	h.reachMu.Lock()
	defer h.reachMu.Unlock()
	if p := h.preferred[server]; slices.Contains(addrs, p) {
		return p
	}
	h.preferLocked(server, addrs[0])
	return addrs[0]
}

func (h *Handler) preferLocked(server, addr string) {
	if h.preferred == nil {
		h.preferred = map[string]string{}
	}
	h.preferred[server] = addr
}

func (h *Handler) useServer(server, addr string) {
	h.reachMu.Lock()
	h.preferLocked(server, addr)
	h.reachMu.Unlock()
}

// skipServer moves on from an address that did not answer.
func (h *Handler) skipServer(ctx context.Context, server, failed string) {
	addrs := h.serverAddrs(ctx, server)
	h.useServer(server, addrs[(slices.Index(addrs, failed)+1)%len(addrs)])
}

// Advertised is where a trunk's provider reaches the PBX: the address it saw our
// requests come from, which behind NAT is the router's. Empty until it has answered.
func (h *Handler) Advertised(id int) diago.AdvertisedAddress {
	h.reachMu.Lock()
	defer h.reachMu.Unlock()
	return h.advertised[id]
}

// learnAddress takes our public address from a response's Via (RFC 3581).
func (h *Handler) learnAddress(t config.TrunkConfig, via *sip.ViaHeader) {
	if via == nil {
		return
	}
	received, _ := via.Params.Get("received")
	rport, _ := via.Params.Get("rport")
	port, _ := strconv.Atoi(rport)
	h.setAdvertised(t, received, port)
}

func (h *Handler) setAdvertised(t config.TrunkConfig, host string, port int) {
	if net.ParseIP(host) == nil || port < 1 || port > 65535 {
		return
	}
	a := diago.AdvertisedAddress{Host: host, Port: port}
	h.reachMu.Lock()
	defer h.reachMu.Unlock()
	if h.advertised[t.ID] == a {
		return
	}
	if h.advertised == nil {
		h.advertised = map[int]diago.AdvertisedAddress{}
	}
	h.advertised[t.ID] = a
	if h.Log != nil {
		h.Log.Info("trunk sees us at", "trunk", t.Name, "address", net.JoinHostPort(host, strconv.Itoa(port)))
	}
}
