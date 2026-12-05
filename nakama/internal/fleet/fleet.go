// Package fleet tracks Arena Server processes and allocates matches to them.
//
// Nakama does NOT start or supervise Arena Servers. Processes are started by
// the host's supervisor (systemd template units / Docker Compose replicas,
// restart=always) and register themselves by calling the server-to-server RPC
// arena_server_heartbeat every HeartbeatEvery. This package is the single
// source of truth for which processes are alive and how loaded they are.
//
// Phase 0: in-memory (one Nakama node). Phase 6 moves the same logic onto
// arena.arena_server rows with SELECT ... FOR UPDATE SKIP LOCKED so several
// Nakama nodes can allocate concurrently.
package fleet

import (
	"errors"
	"sort"
	"sync"
	"time"
)

const (
	HeartbeatEvery = 5 * time.Second
	DeadAfter      = 15 * time.Second // 3 missed heartbeats
	ReserveTTL     = 30 * time.Second // reserved-but-never-started matches expire
)

type Status string

const (
	Active   Status = "active"
	Draining Status = "draining"
	Dead     Status = "dead"
)

// Heartbeat is what an Arena Server reports.
type Heartbeat struct {
	ServerID      string   `json:"server_id"`
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	Region        string   `json:"region"`
	Build         string   `json:"build"`
	SimVersion    int      `json:"sim_version"`
	CapacitySlots int      `json:"capacity_slots"`
	Players       int      `json:"players"`
	Matches       []string `json:"matches"` // ids of matches currently hosted
	TickP99Us     int      `json:"tick_p99_us"`
	Draining      bool     `json:"draining"`
}

type Server struct {
	Heartbeat
	Status        Status
	LastHeartbeat time.Time
	Reserved      map[string]reservation // match id -> reservation
}

type reservation struct {
	slots int
	at    time.Time
}

// Allocation is where a new match goes.
type Allocation struct {
	MatchID  string
	ServerID string
	Host     string
	Port     int
}

// Event is emitted for matches that must be aborted (server died or the
// reservation expired) so callers can notify players and release state.
type Event struct {
	MatchID  string
	ServerID string
	Reason   string
}

type Registry struct {
	mu      sync.Mutex
	servers map[string]*Server
	matchOn map[string]string // match id -> server id
	now     func() time.Time
}

func NewRegistry(now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{servers: map[string]*Server{}, matchOn: map[string]string{}, now: now}
}

// OnHeartbeat registers or refreshes a server. Reservations that the server now
// reports as hosted are confirmed (removed from the reserved set).
func (r *Registry) OnHeartbeat(hb Heartbeat) error {
	if hb.ServerID == "" || hb.Host == "" || hb.Port <= 0 || hb.CapacitySlots <= 0 {
		return errors.New("fleet: invalid heartbeat")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.servers[hb.ServerID]
	if !ok || s.Status == Dead {
		s = &Server{Reserved: map[string]reservation{}}
		r.servers[hb.ServerID] = s
	}
	s.Heartbeat = hb
	s.LastHeartbeat = r.now()
	s.Status = Active
	if hb.Draining {
		s.Status = Draining
	}
	for _, m := range hb.Matches {
		delete(s.Reserved, m)
		r.matchOn[m] = hb.ServerID
	}
	return nil
}

func (s *Server) freeSlots() int {
	used := s.Players
	for _, rv := range s.Reserved {
		used += rv.slots
	}
	return s.CapacitySlots - used
}

var ErrNoCapacity = errors.New("fleet: no arena server with free capacity")

// Allocate picks the least-loaded healthy server with the right simulation
// version (and region when given) and reserves `slots` player slots on it.
func (r *Registry) Allocate(matchID string, slots, simVersion int, region string) (Allocation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var cands []*Server
	for _, s := range r.servers {
		if s.Status != Active || now.Sub(s.LastHeartbeat) > DeadAfter || s.SimVersion != simVersion {
			continue
		}
		if region != "" && s.Region != region {
			continue
		}
		if s.freeSlots() >= slots {
			cands = append(cands, s)
		}
	}
	if len(cands) == 0 {
		return Allocation{}, ErrNoCapacity
	}
	sort.Slice(cands, func(i, j int) bool {
		fi, fj := cands[i].freeSlots(), cands[j].freeSlots()
		if fi != fj {
			return fi > fj
		}
		return cands[i].ServerID < cands[j].ServerID
	})
	s := cands[0]
	s.Reserved[matchID] = reservation{slots: slots, at: now}
	r.matchOn[matchID] = s.ServerID
	return Allocation{MatchID: matchID, ServerID: s.ServerID, Host: s.Host, Port: s.Port}, nil
}

// Locate returns where a match runs (used for reconnection).
func (r *Registry) Locate(matchID string) (Allocation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sid, ok := r.matchOn[matchID]
	if !ok {
		return Allocation{}, false
	}
	s := r.servers[sid]
	if s == nil || s.Status == Dead {
		return Allocation{}, false
	}
	return Allocation{MatchID: matchID, ServerID: sid, Host: s.Host, Port: s.Port}, true
}

// MatchEnded forgets a finished match (called after its result is ingested).
func (r *Registry) MatchEnded(matchID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sid, ok := r.matchOn[matchID]; ok {
		if s := r.servers[sid]; s != nil {
			delete(s.Reserved, matchID)
		}
		delete(r.matchOn, matchID)
	}
}

// Sweep marks silent servers dead and expires stale reservations. It returns
// the matches that must be aborted. Run every few seconds.
func (r *Registry) Sweep() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var out []Event
	for sid, s := range r.servers {
		if s.Status != Dead && now.Sub(s.LastHeartbeat) > DeadAfter {
			s.Status = Dead
			for mid, on := range r.matchOn {
				if on == sid {
					out = append(out, Event{MatchID: mid, ServerID: sid, Reason: "server_dead"})
					delete(r.matchOn, mid)
				}
			}
			s.Reserved = map[string]reservation{}
			continue
		}
		for mid, rv := range s.Reserved {
			if now.Sub(rv.at) > ReserveTTL {
				delete(s.Reserved, mid)
				delete(r.matchOn, mid)
				out = append(out, Event{MatchID: mid, ServerID: sid, Reason: "never_started"})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MatchID < out[j].MatchID })
	return out
}

// Snapshot returns a copy of all servers (for the admin/status RPC).
func (r *Registry) Snapshot() []Server {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Server, 0, len(r.servers))
	for _, s := range r.servers {
		cp := *s
		cp.Reserved = nil
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ServerID < out[j].ServerID })
	return out
}
