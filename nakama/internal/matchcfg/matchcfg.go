// Package matchcfg encodes MatchConfig exactly like the GDScript core
// (src/core/rules/match_config.gd: to_bytes). Little-endian:
// u16 sim_version, u8 mode, i64 seed, u8 player_count, u8 ghost_count.
package matchcfg

import (
	"encoding/binary"
	"errors"
)

const (
	ModeClassic  = 0
	ModeArenaFFA = 1
)

// CurrentSimVersion must equal SimVersion.SIM_VERSION in pacman-client
// (src/core/version.gd). Arena Servers reject tickets for any other version.
const CurrentSimVersion = 2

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

func Parse(b []byte) (Config, error) {
	if len(b) < 13 {
		return Config{}, errors.New("matchcfg: short buffer")
	}
	return Config{
		SimVersion:  binary.LittleEndian.Uint16(b[0:2]),
		Mode:        b[2],
		Seed:        int64(binary.LittleEndian.Uint64(b[3:11])),
		PlayerCount: b[11],
		GhostCount:  b[12],
	}, nil
}
