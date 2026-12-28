package pbx

import (
	"testing"
	"time"
)

func TestForkGuard(t *testing.T) {
	var g forkGuard
	now := time.Now()
	if dup, _ := g.duplicate("a", now); dup {
		t.Fatal("first call taken for a copy")
	}
	if dup, _ := g.duplicate("a", now.Add(5*time.Millisecond)); !dup {
		t.Fatal("copy 5 ms later not recognised")
	}
	dup, doneB := g.duplicate("b", now.Add(5*time.Millisecond))
	if dup {
		t.Fatal("another caller taken for a copy")
	}
	doneB()
	if dup, _ := g.duplicate("b", now.Add(10*time.Millisecond)); dup {
		t.Fatal("a call after the first one ended taken for a copy")
	}
	if dup, _ := g.duplicate("a", now.Add(forkWindow)); dup {
		t.Fatal("a call a second later taken for a copy")
	}
	g.duplicate("c", now.Add(3*forkWindow))
	if n := len(g.seen); n != 1 {
		t.Fatalf("%d entries kept, want old ones dropped", n)
	}
}
