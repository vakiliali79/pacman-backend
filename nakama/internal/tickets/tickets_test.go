package tickets

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vakiliali79/pacman-backend/nakama/internal/matchcfg"
)

var secret = []byte("interop-test-secret")

func TestSignVerifyRoundTrip(t *testing.T) {
	cfg := matchcfg.Config{SimVersion: matchcfg.CurrentSimVersion, Mode: 1, Seed: -987654321, PlayerCount: 8, GhostCount: 4}
	p := Payload{V: 1, Kid: 1, MatchID: "m", UserID: "u", Slot: 3, ServerID: "s",
		Cfg: base64.StdEncoding.EncodeToString(cfg.Bytes()), Exp: time.Now().Add(TTL).Unix()}
	tk, err := Sign(p, secret)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Verify(tk, secret, time.Now())
	if err != nil || got.Slot != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := Verify(tk, []byte("other"), time.Now()); err == nil {
		t.Fatal("wrong secret must fail")
	}
	if _, err := Verify(tk, secret, time.Now().Add(2*TTL)); err == nil {
		t.Fatal("expired must fail")
	}
	tampered := strings.Replace(tk, tk[5:9], "AAAA", 1)
	if _, err := Verify(tampered, secret, time.Now()); err == nil {
		t.Fatal("tampered must fail")
	}
}

func TestMatchConfigBytesMatchGDScript(t *testing.T) {
	// Expected bytes produced by MatchConfig.to_bytes() in Godot for the same values.
	cfg := matchcfg.Config{SimVersion: matchcfg.CurrentSimVersion, Mode: 1, Seed: 0x123456789ABC, PlayerCount: 8, GhostCount: 4}
	want := []byte{matchcfg.CurrentSimVersion, 0, 1, 0xBC, 0x9A, 0x78, 0x56, 0x34, 0x12, 0, 0, 8, 4}
	if string(cfg.Bytes()) != string(want) {
		t.Fatalf("got % x", cfg.Bytes())
	}
	back, _ := matchcfg.Parse(want)
	if back != cfg {
		t.Fatal("parse mismatch")
	}
}

// Cross-language fixtures (docs/phase3-design.md §4.6): Go verifies tickets
// signed by GDScript (current version mode 1 and mode 2, and the kept v3
// and v2 ones), and writes tickets for GDScript to verify (pacman-client
// tests/unit/ticket_test.gd): current version mode 1 and mode 2, and a
// handcrafted (v2, mode 2) one that every reader must reject. The v2 and
// v3 fixtures are kept unchanged (Phase 4.6: current = version 4).
func TestInteropFixtures(t *testing.T) {
	gd := []struct {
		file string
		ver  uint16
		mode uint8
	}{
		{"ticket_from_gdscript.txt", matchcfg.CurrentSimVersion, matchcfg.ModeArenaFFA},
		{"ticket_from_gdscript_mode2.txt", matchcfg.CurrentSimVersion, matchcfg.ModeArenaTimed},
		{"ticket_from_gdscript_v3.txt", 3, matchcfg.ModeArenaFFA},
		{"ticket_from_gdscript_v3_mode2.txt", 3, matchcfg.ModeArenaTimed},
		{"ticket_from_gdscript_v2.txt", 2, matchcfg.ModeArenaFFA},
	}
	for _, f := range gd {
		b, err := os.ReadFile("../../../testdata/" + f.file)
		if err != nil {
			t.Fatalf("%s: %v", f.file, err)
		}
		p, err := Verify(strings.TrimSpace(string(b)), secret, time.Unix(1700000000, 0))
		if err != nil || p.MatchID != "interop-match" || p.Slot != 5 {
			t.Fatalf("%s: GDScript ticket rejected: %+v %v", f.file, p, err)
		}
		raw, _ := base64.StdEncoding.DecodeString(p.Cfg)
		cfg, err := matchcfg.Parse(raw)
		if err != nil || cfg.SimVersion != f.ver || cfg.Mode != f.mode || cfg.PlayerCount != 8 || cfg.Seed != 42 {
			t.Fatalf("%s: cfg %+v %v", f.file, cfg, err)
		}
	}
	goFixtures := []struct {
		file string
		cfg  matchcfg.Config
	}{
		{"ticket_from_go.txt", matchcfg.Config{SimVersion: matchcfg.CurrentSimVersion, Mode: matchcfg.ModeArenaFFA, Seed: 42, PlayerCount: 8, GhostCount: 4}},
		{"ticket_from_go_mode2.txt", matchcfg.Config{SimVersion: matchcfg.CurrentSimVersion, Mode: matchcfg.ModeArenaTimed, Seed: 42, PlayerCount: 8, GhostCount: 4}},
		{"ticket_from_go_v2_mode2.txt", matchcfg.Config{SimVersion: 2, Mode: matchcfg.ModeArenaTimed, Seed: 42, PlayerCount: 8, GhostCount: 4}},
	}
	for _, f := range goFixtures {
		tk, _ := Sign(Payload{V: 1, Kid: 1, MatchID: "interop-match", UserID: "user-go", Slot: 6, ServerID: "interop-server",
			Cfg: base64.StdEncoding.EncodeToString(f.cfg.Bytes()), Exp: 4102444800, Nonce: 1}, secret)
		_, perr := matchcfg.Parse(f.cfg.Bytes())
		if (perr == nil) != (f.cfg.SimVersion != 2) {
			t.Fatalf("%s: Parse %v", f.file, perr)
		}
		if os.Getenv("WRITE_FIXTURES") == "1" {
			_ = os.WriteFile("../../../testdata/"+f.file, []byte(tk+"\n"), 0o644)
		} else if b, err := os.ReadFile("../../../testdata/" + f.file); err != nil || strings.TrimSpace(string(b)) != tk {
			t.Fatalf("%s: fixture out of date (run with WRITE_FIXTURES=1)", f.file)
		}
	}
	// the kept v2 and v3 Go fixtures still verify and parse
	kept := []struct {
		file string
		ver  uint16
		mode uint8
	}{
		{"ticket_from_go_v2.txt", 2, matchcfg.ModeArenaFFA},
		{"ticket_from_go_v3.txt", 3, matchcfg.ModeArenaFFA},
		{"ticket_from_go_v3_mode2.txt", 3, matchcfg.ModeArenaTimed},
	}
	for _, f := range kept {
		b, err := os.ReadFile("../../../testdata/" + f.file)
		if err != nil {
			t.Fatal(err)
		}
		p, err := Verify(strings.TrimSpace(string(b)), secret, time.Unix(1700000000, 0))
		raw, _ := base64.StdEncoding.DecodeString(p.Cfg)
		if cfg, perr := matchcfg.Parse(raw); err != nil || perr != nil || cfg.SimVersion != f.ver || cfg.Mode != f.mode {
			t.Fatalf("%s: %+v %v %v", f.file, cfg, err, perr)
		}
	}
}
