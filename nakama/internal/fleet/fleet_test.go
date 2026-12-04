package fleet

import (
	"fmt"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func hb(id string, cap, players int) Heartbeat {
	return Heartbeat{ServerID: id, Host: "10.0.0.1", Port: 7777, Region: "eu", SimVersion: 1, CapacitySlots: cap, Players: players}
}

func TestAllocatePicksLeastLoaded(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	r := NewRegistry(c.now)
	_ = r.OnHeartbeat(hb("a", 128, 100))
	_ = r.OnHeartbeat(hb("b", 128, 10))
	a, err := r.Allocate("m1", 8, 1, "eu")
	if err != nil || a.ServerID != "b" {
		t.Fatalf("got %+v %v", a, err)
	}
}

func TestReservationsCountAgainstCapacity(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	r := NewRegistry(c.now)
	_ = r.OnHeartbeat(hb("a", 16, 0))
	if _, err := r.Allocate("m1", 8, 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Allocate("m2", 8, 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Allocate("m3", 8, 1, ""); err != ErrNoCapacity {
		t.Fatalf("expected no capacity, got %v", err)
	}
}

func TestVersionRegionDrainingAndStaleAreSkipped(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	r := NewRegistry(c.now)
	old := hb("old", 128, 0)
	old.SimVersion = 0
	_ = r.OnHeartbeat(old)
	us := hb("us", 128, 0)
	us.Region = "us"
	_ = r.OnHeartbeat(us)
	dr := hb("drain", 128, 0)
	dr.Draining = true
	_ = r.OnHeartbeat(dr)
	_ = r.OnHeartbeat(hb("stale", 128, 0))
	c.add(DeadAfter + time.Second)
	if _, err := r.Allocate("m", 8, 1, "eu"); err != ErrNoCapacity {
		t.Fatalf("expected no capacity, got %v", err)
	}
}

func TestDeadServerAbortsItsMatches(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	r := NewRegistry(c.now)
	h := hb("a", 64, 0)
	_ = r.OnHeartbeat(h)
	_, _ = r.Allocate("m1", 8, 1, "")
	h.Matches = []string{"m1"}
	h.Players = 8
	_ = r.OnHeartbeat(h) // confirmed running
	if _, ok := r.Locate("m1"); !ok {
		t.Fatal("m1 should be locatable")
	}
	c.add(DeadAfter + time.Second)
	ev := r.Sweep()
	if len(ev) != 1 || ev[0].MatchID != "m1" || ev[0].Reason != "server_dead" {
		t.Fatalf("got %+v", ev)
	}
	if _, ok := r.Locate("m1"); ok {
		t.Fatal("m1 must not be locatable on a dead server")
	}
	// The process restarts (supervisor) and re-registers: usable again.
	_ = r.OnHeartbeat(hb("a", 64, 0))
	if _, err := r.Allocate("m2", 8, 1, ""); err != nil {
		t.Fatal(err)
	}
}

func TestUnstartedReservationExpires(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	r := NewRegistry(c.now)
	_ = r.OnHeartbeat(hb("a", 8, 0))
	_, _ = r.Allocate("m1", 8, 1, "")
	c.add(ReserveTTL + time.Second)
	_ = r.OnHeartbeat(hb("a", 8, 0)) // still alive, but m1 never showed up
	ev := r.Sweep()
	if len(ev) != 1 || ev[0].Reason != "never_started" {
		t.Fatalf("got %+v", ev)
	}
	if _, err := r.Allocate("m2", 8, 1, ""); err != nil {
		t.Fatal("capacity should be released:", err)
	}
}

// Phase 3.6 (docs/phase3-design.md §4.3): a sim v2 Arena Server is never
// given a v3 match, even when it is the only server with free capacity;
// a v3 server is chosen as soon as one registers.
func TestV2ServerNeverAllocatedForV3(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	r := NewRegistry(c.now)
	v2 := hb("v2", 128, 0)
	v2.SimVersion = 2
	_ = r.OnHeartbeat(v2)
	if _, err := r.Allocate("m1", 8, 3, ""); err != ErrNoCapacity {
		t.Fatalf("v3 match on a v2 server: %v", err)
	}
	v3 := hb("v3", 16, 8)
	v3.SimVersion = 3
	_ = r.OnHeartbeat(v3)
	for i := 0; i < 5; i++ {
		a, err := r.Allocate(fmt.Sprintf("m%d", i+2), 8, 3, "")
		if i == 0 && (err != nil || a.ServerID != "v3") {
			t.Fatalf("got %+v %v", a, err)
		}
		if i > 0 && err != ErrNoCapacity {
			t.Fatalf("v3 server full: expected no capacity, got %+v %v", a, err)
		}
	}
	if a, err := r.Allocate("old", 8, 2, ""); err != nil || a.ServerID != "v2" {
		t.Fatalf("v2 match still goes to the v2 server: %+v %v", a, err)
	}
}


// Phase 4.6: a sim v3 Arena Server is never given a v4 match.
func TestV3ServerNeverAllocatedForV4(t *testing.T) {
	c := &clock{t: time.Unix(1000, 0)}
	r := NewRegistry(c.now)
	v3 := hb("v3", 128, 0)
	v3.SimVersion = 3
	_ = r.OnHeartbeat(v3)
	if _, err := r.Allocate("m1", 8, 4, ""); err != ErrNoCapacity {
		t.Fatalf("v4 match on a v3 server: %v", err)
	}
	v4 := hb("v4", 16, 0)
	v4.SimVersion = 4
	_ = r.OnHeartbeat(v4)
	if a, err := r.Allocate("m2", 8, 4, ""); err != nil || a.ServerID != "v4" {
		t.Fatalf("v4 match: %+v %v", a, err)
	}
	if a, err := r.Allocate("m3", 8, 3, ""); err != nil || a.ServerID != "v3" {
		t.Fatalf("v3 match still goes to the v3 server: %+v %v", a, err)
	}
}
