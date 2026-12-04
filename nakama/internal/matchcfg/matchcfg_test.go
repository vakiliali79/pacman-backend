package matchcfg

import "testing"

func TestV3RoundTrip(t *testing.T) {
	for _, mode := range []uint8{ModeClassic, ModeArenaFFA, ModeArenaTimed} {
		c := Config{SimVersion: CurrentSimVersion, Mode: mode, Seed: -1234567890123, PlayerCount: 8, GhostCount: 4}
		b := c.Bytes()
		if len(b) != 13 || b[0] != CurrentSimVersion || b[1] != 0 || b[2] != mode {
			t.Fatalf("mode %d: bytes % x", mode, b)
		}
		back, err := Parse(b)
		if err != nil || back != c {
			t.Fatalf("mode %d: %+v %v", mode, back, err)
		}
	}
}

// The same table as pacman-client's SimVersion.check() (version_compat_test.gd).
func TestVersionModeTable(t *testing.T) {
	cases := []struct {
		v    uint16
		mode uint8
		want error
	}{
		{2, ModeClassic, nil}, {2, ModeArenaFFA, nil}, {2, ModeArenaTimed, ErrModeNotInVersion},
		{3, ModeClassic, nil}, {3, ModeArenaFFA, nil}, {3, ModeArenaTimed, nil},
		{2, 3, ErrUnknownMode}, {3, 3, ErrUnknownMode}, {3, 255, ErrUnknownMode},
		{4, ModeClassic, nil}, {4, ModeArenaFFA, nil}, {4, ModeArenaTimed, nil}, {4, 3, ErrUnknownMode},
		{1, ModeArenaFFA, ErrVersion}, {5, ModeArenaFFA, ErrVersion}, {0, ModeClassic, ErrVersion}, {5, ModeArenaTimed, ErrVersion},
	}
	for _, c := range cases {
		if got := Check(c.v, c.mode); got != c.want {
			t.Errorf("Check(%d, %d) = %v, want %v", c.v, c.mode, got, c.want)
		}
		_, err := Parse(Config{SimVersion: c.v, Mode: c.mode, Seed: 1, PlayerCount: 8, GhostCount: 4}.Bytes())
		if err != c.want {
			t.Errorf("Parse(%d, %d) = %v, want %v", c.v, c.mode, err, c.want)
		}
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	if _, err := Parse([]byte{3, 0, 2}); err == nil {
		t.Fatal("short buffer must fail")
	}
	for _, n := range []uint8{0, 9, 255} {
		if _, err := Parse(Config{SimVersion: 3, Mode: ModeArenaTimed, PlayerCount: n}.Bytes()); err != ErrPlayerCount {
			t.Errorf("player_count %d: %v", n, err)
		}
	}
}
