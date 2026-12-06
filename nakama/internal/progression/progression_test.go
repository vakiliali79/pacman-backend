package progression

import (
	"testing"
	"time"
)

func classic(score int64, level int) Result {
	return Result{Mode: ModeClassic, Players: 1, Rank: 1, Score: score, LevelReached: level, Ticks: 3000}
}

func arena(rank, players int, score int64) Result {
	return Result{Mode: ModeArena, Players: players, Rank: rank, Score: score, Ticks: 5400}
}

func TestXP(t *testing.T) {
	cases := []struct {
		name string
		r    Result
		want int
	}{
		{"classic small", classic(1234, 1), 20 + 12},
		{"classic capped score and levels", classic(1_000_000, 40), 20 + 150 + 100},
		{"classic level 3", classic(0, 3), 20 + 20},
		{"arena win", arena(1, 8, 3000), 20 + 40 + 15},
		{"arena third", arena(3, 8, 1000), 20 + 20 + 5},
		{"arena fourth", arena(4, 8, 400), 20 + 2},
		{"arena score cap", arena(5, 8, 1_000_000), 20 + 60},
		{"too short", Result{Mode: ModeArena, Players: 8, Rank: 1, Score: 9999, Ticks: MinTicks - 1}, 0},
	}
	for _, c := range cases {
		if got := XP(c.r); got != c.want {
			t.Errorf("%s: XP = %d, want %d", c.name, got, c.want)
		}
	}
	// a lone player in an Arena mode gets no placement bonus
	if got := XP(Result{Mode: ModeLargeArena, Players: 1, Rank: 1, Score: 0, Ticks: 5400}); got != 20 {
		t.Errorf("solo arena XP = %d", got)
	}
}

func TestDailyCap(t *testing.T) {
	award, today := ApplyDailyCap(1400, "2026-12-05", "2026-12-05", 300)
	if award != 100 || today != DailyCap {
		t.Fatalf("cap: award %d today %d", award, today)
	}
	award, today = ApplyDailyCap(DailyCap, "2026-12-05", "2026-12-05", 50)
	if award != 0 || today != DailyCap {
		t.Fatalf("at cap: award %d today %d", award, today)
	}
	award, today = ApplyDailyCap(DailyCap, "2026-12-04", "2026-12-05", 50)
	if award != 50 || today != 50 {
		t.Fatalf("new day: award %d today %d", award, today)
	}
	award, _ = ApplyDailyCap(0, "", "2026-12-05", 0)
	if award != 0 {
		t.Fatalf("zero gain")
	}
	if Day(time.Date(2026, 12, 5, 23, 59, 0, 0, time.FixedZone("x", 3*3600))) != "2026-12-05" {
		t.Fatal("Day must be UTC")
	}
}

func TestLevels(t *testing.T) {
	for _, c := range []struct {
		xp   int64
		want int
	}{{0, 1}, {99, 1}, {100, 2}, {299, 2}, {300, 3}, {600, 4}, {1000, 5}, {4500, 10}, {1 << 40, MaxLevel}} {
		if got := LevelForXP(c.xp); got != c.want {
			t.Errorf("LevelForXP(%d) = %d, want %d", c.xp, got, c.want)
		}
	}
	for l := 1; l < MaxLevel; l++ {
		if XPForLevel(l+1) <= XPForLevel(l) {
			t.Fatalf("levels not increasing at %d", l)
		}
	}
}

func TestStatsAndValidate(t *testing.T) {
	var s Stats
	s.Add(arena(1, 8, 3000))
	s.Add(arena(3, 8, 100))
	s.Add(arena(6, 8, 5000))
	if s.MatchesPlayed != 3 || s.Wins != 1 || s.Top3 != 2 || s.BestScore != 5000 || s.PlayTicks != 3*5400 {
		t.Fatalf("stats %+v", s)
	}
	var c Stats
	c.Add(classic(800, 4))
	if c.Wins != 0 || c.Top3 != 0 || c.HighestLevel != 4 {
		t.Fatalf("classic has no placements: %+v", c)
	}
	bad := []Result{
		{Mode: "daily", Players: 1, Rank: 1, Ticks: 1000},
		{Mode: ModeArena, Players: 9, Rank: 1, Ticks: 1000},
		{Mode: ModeArena, Players: 4, Rank: 5, Ticks: 1000},
		{Mode: ModeArena, Players: 4, Rank: 1, Score: -1, Ticks: 1000},
		{Mode: ModeArena, Players: 4, Rank: 1, Ticks: 0},
	}
	for i, r := range bad {
		if r.Validate() == nil {
			t.Errorf("bad result %d accepted", i)
		}
	}
	if classic(10, 1).Validate() != nil || ModeName(2) != ModeLargeArena || ModeName(7) != "" {
		t.Fatal("valid result refused or mode names wrong")
	}
}

func TestAchievements(t *testing.T) {
	prev := map[string]int{}
	all := map[string]Stats{}
	apply := func(r Result) []string {
		s := all[r.Mode]
		s.Add(r)
		all[r.Mode] = s
		ch, un := Progress(prev, r, all)
		for k, v := range ch {
			prev[k] = v
		}
		return un
	}
	un := apply(classic(12000, 5))
	want := map[string]bool{"first_run": true, "classic_10k": true, "classic_level_5": true}
	if len(un) != len(want) {
		t.Fatalf("unlocked %v", un)
	}
	for _, id := range un {
		if !want[id] {
			t.Fatalf("unexpected unlock %s", id)
		}
	}
	if un := apply(arena(1, 3, 100)); len(un) != 0 {
		t.Fatalf("win against 2 opponents must not unlock arena_win: %v", un)
	}
	if un := apply(arena(1, 4, 100)); len(un) != 1 || un[0] != "arena_win" {
		t.Fatalf("arena_win: %v", un)
	}
	if prev["runs_50"] != 3 {
		t.Fatalf("runs_50 progress %d", prev["runs_50"])
	}
	// progress is capped and never goes down; an unlock happens once
	for i := 0; i < 60; i++ {
		un = apply(arena(2, 8, 10))
		for _, id := range un {
			if id != "runs_50" || i != 46 {
				t.Fatalf("unlock %s at %d", id, i)
			}
		}
	}
	if prev["runs_50"] != 50 || prev["classic_10k"] != 1 {
		t.Fatalf("caps: %v", prev)
	}
	// ids and targets match the migration's seed
	seed := map[string]int{"first_run": 1, "runs_50": 50, "classic_10k": 1, "classic_level_5": 1,
		"arena_win": 1, "large_arena_win": 1, "ghosts_100": 100, "pellets_5000": 5000}
	if len(Catalogue) != len(seed) {
		t.Fatal("catalogue size differs from migration 0003")
	}
	for _, a := range Catalogue {
		if seed[a.ID] != a.Target {
			t.Fatalf("%s target %d differs from migration 0003", a.ID, a.Target)
		}
	}
}
