// Package guard blocks addresses that keep failing to log in.
package guard

import (
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// What was logged in to. An address is blocked for one of them only: a phone with an
// old password must not lock its owner out of the web UI.
const (
	Phone = "phone"
	Web   = "web"
)

// Limits says when to block. Failures 0 switches blocking off.
type Limits struct {
	Failures int
	Window   time.Duration // in which the failures have to happen
	Block    time.Duration
	Never    []string // addresses and networks (CIDR) that are never blocked
}

// Block is a blocked address.
type Block struct {
	Service string
	Addr    string
	Last    string // the user name tried last
	Tries   int    // failures, including those refused while blocked
	Since   time.Time
	Until   time.Time
}

type key struct{ service, addr string }

type record struct {
	failures []time.Time
	last     string
	block    *Block
}

// maxAddrs bounds the memory a flood from many (forged) addresses can use.
const maxAddrs = 10000

// Guard counts failures per address. It forgets everything on a restart.
type Guard struct {
	mu     sync.Mutex
	limits Limits
	byKey  map[key]*record
	now    func() time.Time
	// OnBlock, if set, is called without locks held when an address gets blocked.
	OnBlock func(Block)
}

func New(l Limits) *Guard {
	return &Guard{limits: l, byKey: map[key]*record{}, now: time.Now}
}

func (g *Guard) SetLimits(l Limits) {
	g.mu.Lock()
	g.limits = l
	g.mu.Unlock()
}

// Host is the address part of host:port.
func Host(addr string) string {
	if h, _, err := net.SplitHostPort(addr); err == nil {
		addr = h
	}
	if ip := net.ParseIP(strings.Trim(addr, "[]")); ip != nil {
		return ip.String()
	}
	return addr
}

// Fail records a failed login of user from addr (with or without port).
func (g *Guard) Fail(service, addr, user string) {
	if g == nil {
		return
	}
	addr = Host(addr)
	g.mu.Lock()
	if addr == "" || g.limits.Failures <= 0 || exempt(g.limits.Never, addr) {
		g.mu.Unlock()
		return
	}
	now := g.now()
	k := key{service, addr}
	r := g.byKey[k]
	if r == nil {
		if len(g.byKey) >= maxAddrs {
			g.pruneLocked(now)
		}
		if len(g.byKey) >= maxAddrs {
			g.mu.Unlock()
			return
		}
		r = &record{}
		g.byKey[k] = r
	}
	r.last = user
	if r.block != nil && now.Before(r.block.Until) {
		r.block.Tries++
		r.block.Last = user
		g.mu.Unlock()
		return
	}
	r.block = nil
	r.failures = append(recent(r.failures, now.Add(-g.limits.Window)), now)
	var notify func(Block)
	var b Block
	if len(r.failures) >= g.limits.Failures {
		b = Block{Service: service, Addr: addr, Last: user, Tries: len(r.failures), Since: now, Until: now.Add(g.limits.Block)}
		blocked := b
		r.block, r.failures = &blocked, nil
		notify = g.OnBlock
	}
	g.mu.Unlock()
	if notify != nil {
		notify(b)
	}
}

// Forget clears the failures of an address that has logged in.
func (g *Guard) Forget(service, addr string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	delete(g.byKey, key{service, Host(addr)})
	g.mu.Unlock()
}

// Blocked reports whether addr is blocked now, and until when.
func (g *Guard) Blocked(service, addr string) (until time.Time, blocked bool) {
	if g == nil {
		return time.Time{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	addr = Host(addr)
	r := g.byKey[key{service, addr}]
	if r == nil || r.block == nil || !g.now().Before(r.block.Until) ||
		g.limits.Failures <= 0 || exempt(g.limits.Never, addr) {
		return time.Time{}, false
	}
	return r.block.Until, true
}

// List returns the addresses blocked now, the latest first.
func (g *Guard) List() []Block {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.pruneLocked(now)
	var out []Block
	for k, r := range g.byKey {
		if r.block != nil && g.limits.Failures > 0 && !exempt(g.limits.Never, k.addr) {
			out = append(out, *r.block)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.After(out[j].Since) })
	return out
}

func (g *Guard) pruneLocked(now time.Time) {
	for k, r := range g.byKey {
		if r.block != nil && !now.Before(r.block.Until) {
			r.block = nil
		}
		r.failures = recent(r.failures, now.Add(-g.limits.Window))
		if r.block == nil && len(r.failures) == 0 {
			delete(g.byKey, k)
		}
	}
}

func recent(times []time.Time, since time.Time) []time.Time {
	for len(times) > 0 && !times[0].After(since) {
		times = times[1:]
	}
	return times
}

func exempt(never []string, addr string) bool {
	ip := net.ParseIP(addr)
	for _, n := range never {
		if _, network, err := net.ParseCIDR(n); err == nil {
			if ip != nil && network.Contains(ip) {
				return true
			}
		} else if Host(n) == addr {
			return true
		}
	}
	return false
}
