package runs

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// A real replay written by the client (pacman-client tests/fixtures/replays).
func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../../testdata/small_arena_normal_1v7_s3302.parp")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func payload(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func submit(replay []byte) map[string]any {
	return map[string]any{"run_id": "0b6f3d1c-7a52-4c1e-9f0e-3c2b1a0d9e8f", "mode": "arena", "sim_version": 4,
		"bot_skill": -1, "claimed_score": 120, "replay": base64.StdEncoding.EncodeToString(replay)}
}

func TestParseSubmit(t *testing.T) {
	good := fixture(t)
	s, err := ParseSubmit(payload(submit(good)))
	if err != nil || len(s.Bytes()) != len(good) {
		t.Fatalf("valid submit refused: %v", err)
	}
	bad := func(name string, m map[string]any, want error) {
		t.Helper()
		if _, err := ParseSubmit(payload(m)); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", name, err, want)
		}
	}
	m := submit(good)
	m["run_id"] = "not-a-uuid"
	bad("run id", m, ErrRunID)
	m = submit(good)
	m["mode"] = "daily"
	bad("mode", m, ErrMode)
	m = submit(good)
	m["bot_skill"] = 9
	bad("bot skill", m, ErrPayload)
	m = submit(good)
	m["xp"] = 1000
	bad("unknown field", m, ErrPayload)
	m = submit(good)
	m["replay"] = "@@@"
	bad("base64", m, ErrReplay)
	// one flipped byte breaks the SHA-256 trailer
	flipped := append([]byte(nil), good...)
	flipped[20] ^= 1
	bad("corrupt", submit(flipped), ErrReplay)
	bad("truncated", submit(good[:len(good)-1]), ErrReplay)
	other := append([]byte("XXXX"), good[4:]...)
	bad("magic", submit(other), ErrReplay)
	bad("too large", submit(make([]byte, MaxReplayBytes+1)), ErrTooLarge)
	if _, err := ParseSubmit(strings.Repeat("x", MaxRequestBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized request: %v", err)
	}
}

func TestCheckFramingRecomputedTrailer(t *testing.T) {
	// The trailer only detects accidents: a tampered body with a fresh
	// trailer passes the framing check and is left to the verifier.
	b := append([]byte(nil), fixture(t)...)
	b[20] ^= 1
	body := b[:len(b)-sha256.Size]
	sum := sha256.Sum256(body)
	if err := CheckFraming(append(body, sum[:]...)); err != nil {
		t.Fatalf("framing with a recomputed trailer: %v", err)
	}
}

func TestParseVerdict(t *testing.T) {
	ok := `{"run_id":"0b6f3d1c-7a52-4c1e-9f0e-3c2b1a0d9e8f","attempt":1,"ok":true,"error":"","sim_version":4,
		"result":{"mode":"arena","players":8,"rank":1,"score":3000,"items":120,"deaths":1,"ghosts_eaten":2,
		"rivals_eaten":0,"level_reached":0,"ticks":5400,"difficulty":1}}`
	if _, err := ParseVerdict(ok); err != nil {
		t.Fatalf("valid verdict refused: %v", err)
	}
	for name, p := range map[string]string{
		"rank out of range": strings.Replace(ok, `"rank":1`, `"rank":9`, 1),
		"no result":         `{"run_id":"0b6f3d1c-7a52-4c1e-9f0e-3c2b1a0d9e8f","attempt":1,"ok":true,"error":"","sim_version":4}`,
		"rejected no error": `{"run_id":"0b6f3d1c-7a52-4c1e-9f0e-3c2b1a0d9e8f","attempt":1,"ok":false,"error":"","sim_version":4}`,
		"attempt 0":         strings.Replace(ok, `"attempt":1`, `"attempt":0`, 1),
		"unknown field":     strings.Replace(ok, `"ok":true`, `"ok":true,"xp":5`, 1),
	} {
		if _, err := ParseVerdict(p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := ParseVerdict(`{"run_id":"0b6f3d1c-7a52-4c1e-9f0e-3c2b1a0d9e8f","attempt":2,"ok":false,"error":"bot_mismatch","sim_version":4}`); err != nil {
		t.Fatalf("rejection verdict refused: %v", err)
	}
}
