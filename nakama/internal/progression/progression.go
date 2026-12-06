// Package progression holds the Phase 7 progression rules: XP for a verified
// run, the daily XP cap, account levels, per-mode statistics and achievement
// progress (docs/03-game-design.md §9, pacman-client docs/phase7-plan.md).
// Pure functions: the database code in the module applies them inside one
// transaction, from a verifier verdict only.
package progression

import (
	"fmt"
	"time"
)

// Modes, as stored in arena.player_stats and arena.single_player_run.
const (
	ModeClassic    = "classic"
	ModeArena      = "arena"
	ModeLargeArena = "large_arena"
)

// MatchConfig mode ids (the client's MatchConfig.MODE_*, matchcfg).
var modeNames = map[int]string{0: ModeClassic, 1: ModeArena, 2: ModeLargeArena}

// ModeName maps a MatchConfig mode id to its stats name ("" if unknown).
func ModeName(id int) string { return modeNames[id] }

const (
	// MinTicks: a run shorter than 30 s of simulation (30 Hz) earns nothing.
	MinTicks = 900
	// DailyCap: XP one account can earn per UTC day.
	DailyCap = 1500
	// MaxLevel: the account level stops here.
	MaxLevel = 100
	// Participation XP for every counted run.
	participationXP = 20
)

// Result is the player's game as the verifier re-simulated it. Nothing in it
// comes from the client.
type Result struct {
	Mode         string `json:"mode"`
	Players      int    `json:"players"`
	Rank         int    `json:"rank"`
	Score        int64  `json:"score"`
	Items        int64  `json:"items"`
	Deaths       int64  `json:"deaths"`
	GhostsEaten  int64  `json:"ghosts_eaten"`
	RivalsEaten  int64  `json:"rivals_eaten"`
	LevelReached int    `json:"level_reached"`
	Ticks        int64  `json:"ticks"`
	Difficulty   int    `json:"difficulty"`
}

// Validate checks the ranges a real game can produce.
func (r Result) Validate() error {
	switch {
	case r.Mode != ModeClassic && r.Mode != ModeArena && r.Mode != ModeLargeArena:
		return fmt.Errorf("unknown mode %q", r.Mode)
	case r.Players < 1 || r.Players > 8:
		return fmt.Errorf("players %d", r.Players)
	case r.Rank < 1 || r.Rank > r.Players:
		return fmt.Errorf("rank %d of %d", r.Rank, r.Players)
	case r.Score < 0 || r.Items < 0 || r.Deaths < 0 || r.GhostsEaten < 0 || r.RivalsEaten < 0:
		return fmt.Errorf("negative count")
	case r.LevelReached < 0 || r.LevelReached > 10000:
		return fmt.Errorf("level %d", r.LevelReached)
	case r.Ticks < 1 || r.Ticks > 4*3600*30:
		return fmt.Errorf("ticks %d", r.Ticks)
	}
	return nil
}

// Counts reports whether the run is long enough to count at all.
func (r Result) Counts() bool { return r.Ticks >= MinTicks }

// competitive: placement means something (an Arena mode with opponents).
func (r Result) competitive() bool { return r.Mode != ModeClassic && r.Players >= 2 }

// Won: first place against at least one opponent in an Arena mode.
func (r Result) Won() bool { return r.competitive() && r.Rank == 1 }

// Top3: placed in the first three against at least one opponent.
func (r Result) Top3() bool { return r.competitive() && r.Rank <= 3 }

// XP before the daily cap: participation plus performance.
//   - Classic: score / 100 (at most 150) plus 10 per level cleared (at most 100).
//   - Arena modes: 40 for first place, 20 for second or third, plus
//     score / 200 (at most 60).
func XP(r Result) int {
	if !r.Counts() {
		return 0
	}
	xp := participationXP
	if r.Mode == ModeClassic {
		xp += int(min(r.Score/100, 150))
		xp += min(10*max(r.LevelReached-1, 0), 100)
		return xp
	}
	if r.Won() {
		xp += 40
	} else if r.Top3() {
		xp += 20
	}
	return xp + int(min(r.Score/200, 60))
}

// Day is the UTC calendar day used by the daily cap.
func Day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// ApplyDailyCap returns the XP awarded and the new xp_today, given the
// stored xp_today for storedDay ("" if never) and the gain on day today.
func ApplyDailyCap(xpToday int, storedDay, today string, gain int) (award, newToday int) {
	if storedDay != today {
		xpToday = 0
	}
	award = max(0, min(gain, DailyCap-xpToday))
	return award, xpToday + award
}

// XPForLevel is the total XP needed to reach level l: 50·l·(l−1)
// (level 2 at 100, 3 at 300, 4 at 600, 5 at 1000, 10 at 4500).
func XPForLevel(l int) int64 {
	if l <= 1 {
		return 0
	}
	return 50 * int64(l) * int64(l-1)
}

// LevelForXP is the account level of a total XP.
func LevelForXP(xp int64) int {
	l := 1
	for l < MaxLevel && XPForLevel(l+1) <= xp {
		l++
	}
	return l
}

// Stats is one row of arena.player_stats.
type Stats struct {
	MatchesPlayed int   `json:"matches_played"`
	Wins          int   `json:"wins"`
	Top3          int   `json:"top3"`
	BestScore     int64 `json:"best_score"`
	HighestLevel  int   `json:"highest_level"`
	Pellets       int64 `json:"pellets"`
	GhostsEaten   int64 `json:"ghosts_eaten"`
	RivalsEaten   int64 `json:"rivals_eaten"`
	Deaths        int64 `json:"deaths"`
	PlayTicks     int64 `json:"play_ticks"`
}

// Add counts one run into the stats of its mode.
func (s *Stats) Add(r Result) {
	s.MatchesPlayed++
	if r.Won() {
		s.Wins++
	}
	if r.Top3() {
		s.Top3++
	}
	s.BestScore = max(s.BestScore, r.Score)
	s.HighestLevel = max(s.HighestLevel, r.LevelReached)
	s.Pellets += r.Items
	s.GhostsEaten += r.GhostsEaten
	s.RivalsEaten += r.RivalsEaten
	s.Deaths += r.Deaths
	s.PlayTicks += r.Ticks
}

// Achievement is one entry of the catalogue (seeded by migration 0003 with
// the same ids and targets).
type Achievement struct {
	ID     string
	Target int
	// progress returns the new progress from the previous progress, the
	// run and the stats after the run was counted.
	progress func(prev int, r Result, all map[string]Stats) int
}

func total(all map[string]Stats, f func(Stats) int64) int64 {
	var n int64
	for _, s := range all {
		n += f(s)
	}
	return n
}

func flag(prev int, ok bool) int {
	if ok {
		return 1
	}
	return prev
}

// Catalogue: the achievement rules. Arena wins count against at least three
// opponents.
var Catalogue = []Achievement{
	{"first_run", 1, func(_ int, _ Result, all map[string]Stats) int {
		return int(total(all, func(s Stats) int64 { return int64(s.MatchesPlayed) }))
	}},
	{"runs_50", 50, func(_ int, _ Result, all map[string]Stats) int {
		return int(total(all, func(s Stats) int64 { return int64(s.MatchesPlayed) }))
	}},
	{"classic_10k", 1, func(prev int, r Result, _ map[string]Stats) int {
		return flag(prev, r.Mode == ModeClassic && r.Score >= 10000)
	}},
	{"classic_level_5", 1, func(prev int, r Result, _ map[string]Stats) int {
		return flag(prev, r.Mode == ModeClassic && r.LevelReached >= 5)
	}},
	{"arena_win", 1, func(prev int, r Result, _ map[string]Stats) int {
		return flag(prev, r.Mode == ModeArena && r.Won() && r.Players >= 4)
	}},
	{"large_arena_win", 1, func(prev int, r Result, _ map[string]Stats) int {
		return flag(prev, r.Mode == ModeLargeArena && r.Won() && r.Players >= 4)
	}},
	{"ghosts_100", 100, func(_ int, _ Result, all map[string]Stats) int {
		return int(min(total(all, func(s Stats) int64 { return s.GhostsEaten }), 1<<30))
	}},
	{"pellets_5000", 5000, func(_ int, _ Result, all map[string]Stats) int {
		return int(min(total(all, func(s Stats) int64 { return s.Pellets }), 1<<30))
	}},
}

// Progress applies a counted run to the achievements. prev holds the stored
// progress by id (missing = 0); all holds every mode's stats after the run.
// It returns the new progress (capped at the target) for the ids that
// changed, and the ids that became unlocked.
func Progress(prev map[string]int, r Result, all map[string]Stats) (changed map[string]int, unlocked []string) {
	changed = map[string]int{}
	for _, a := range Catalogue {
		p := prev[a.ID]
		n := min(max(a.progress(p, r, all), p), a.Target)
		if n != p {
			changed[a.ID] = n
			if n >= a.Target && p < a.Target {
				unlocked = append(unlocked, a.ID)
			}
		}
	}
	return changed, unlocked
}
