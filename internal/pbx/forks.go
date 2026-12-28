package pbx

import (
	"strconv"
	"sync"
	"time"

	"github.com/emiago/diago"
)

// forkWindow is how close together two copies of one provider call arrive. A
// provider that rings several destinations of one number can reach this PBX
// along more than one of them: each copy has its own Call-ID and comes from a
// different server, a few milliseconds apart.
const forkWindow = time.Second

// forkGuard remembers the trunk calls in progress that arrived in the last
// forkWindow. A call that has ended is forgotten: whoever rings again is a new call.
type forkGuard struct {
	mu   sync.Mutex
	seen map[string]*time.Time
}

// duplicate reports whether a call with this key arrived within forkWindow and is
// still in progress. If not, it remembers this one until done is called.
func (g *forkGuard) duplicate(key string, now time.Time) (dup bool, done func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seen == nil {
		g.seen = map[string]*time.Time{}
	}
	for k, at := range g.seen {
		if now.Sub(*at) >= forkWindow {
			delete(g.seen, k)
		}
	}
	if _, ok := g.seen[key]; ok {
		return true, func() {}
	}
	at := &now
	g.seen[key] = at
	return false, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.seen[key] == at {
			delete(g.seen, key)
		}
	}
}

// forkKey identifies a provider call by what every copy of it shares: the trunk,
// the caller as shown and the number the provider is delivering to.
func forkKey(trunkID int, in *diago.DialogServerSession) string {
	req := in.InviteRequest
	key := strconv.Itoa(trunkID) + "\x00" + in.FromUser() + "\x00" + displayName(req) + "\x00" + req.Recipient.User
	if to := req.To(); to != nil {
		key += "\x00" + to.Address.User
	}
	return key
}
