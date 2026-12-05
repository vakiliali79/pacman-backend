// Package matchcfg encodes MatchConfig exactly like the GDScript core
// (src/core/rules/match_config.gd: to_bytes). Little-endian:
// u16 sim_version, u8 mode, i64 seed, u8 player_count, u8 ghost_count.
package matchcfg

import (
	"encoding/binary"
	"errors"
)

const (
	ModeClassic    = 0
	ModeArenaFFA   = 1
	ModeArenaTimed = 2 // Large Arena "large_timed", sim version 3+
)

// CurrentSimVersion must equal SimVersion.SIM_VERSION in pacman-client
// (src/core/version.gd). New tickets carry it; the fleet only allocates
// Arena Servers whose heartbeat reports the same version.
const CurrentSimVersion = 4

// Version and mode rules, mirroring SimVersion.SUPPORTED / modes_for() /
// check() in pacman-client (docs/phase3-design.md §4.2): version 2 knows
// modes 0 and 1; version 3 adds mode 2. (v2, mode 2) never exists.
// Version 4 (Phase 4: ghost AI tiers in the Arena modes, carried in the
// ruleset, not in these config bytes) has the same modes as version 3.
var (
	ErrVersion          = errors.New("matchcfg: sim_version_mismatch")
	ErrUnknownMode      = errors.New("matchcfg: unknown_mode")
	ErrModeNotInVersion = errors.New("matchcfg: mode_not_in_version")
	ErrPlayerCount      = errors.New("matchcfg: player_count out of range")
)

// MaxPlayers is the largest arena (8 spawns on both arena maps).
const MaxPlayers = 8

// ModesFor returns the modes that exist in a simulation version (nil when
// the version is unsupported).
func ModesFor(version uint16) []uint8 {
	switch version {
	case 2:
		return []uint8{ModeClassic, ModeArenaFFA}
	case 3, 4:
		return []uint8{ModeClassic, ModeArenaFFA, ModeArenaTimed}
	}
	return nil
}

// Check mirrors SimVersion.check(): nil when (version, mode) can be played.
func Check(version uint16, mode uint8) error {
	modes := ModesFor(version)
	if modes == nil {
		return ErrVersion
	}
	if mode > ModeArenaTimed {
		return ErrUnknownMode
	}
	for _, m := range modes {
		if m == mode {
			return nil
		}
	}
	return ErrModeNotInVersion
}

// Validate checks the version and mode rules and the player count.
func (c Config) Validate() error {
	if err := Check(c.SimVersion, c.Mode); err != nil {
		return err
	}
	if c.PlayerCount < 1 || c.PlayerCount > MaxPlayers {
		return ErrPlayerCount
	}
	return nil
}

type Config struct {
	SimVersion  uint16
	Mode        uint8
	Seed        int64
	PlayerCount uint8
	GhostCount  uint8
}

func (c Config) Bytes() []byte {
	b := make([]byte, 0, 13)
	b = binary.LittleEndian.AppendUint16(b, c.SimVersion)
	b = append(b, c.Mode)
	b = binary.LittleEndian.AppendUint64(b, uint64(c.Seed))
	b = append(b, c.PlayerCount, c.GhostCount)
	return b
}

// Parse decodes and validates a config (version, mode, player count).
func Parse(b []byte) (Config, error) {
	if len(b) < 13 {
		return Config{}, errors.New("matchcfg: short buffer")
	}
	c := Config{
		SimVersion:  binary.LittleEndian.Uint16(b[0:2]),
		Mode:        b[2],
		Seed:        int64(binary.LittleEndian.Uint64(b[3:11])),
		PlayerCount: b[11],
		GhostCount:  b[12],
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}
