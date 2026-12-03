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

// Cross-language fixtures: Go verifies a ticket signed by GDScript, and writes
// one for GDScript to verify (pacman-client tests/unit/ticket_test.gd).
func TestInteropFixtures(t *testing.T) {
	if b, err := os.ReadFile("../../../testdata/ticket_from_gdscript.txt"); err == nil {
		p, err := Verify(strings.TrimSpace(string(b)), secret, time.Unix(1700000000, 0))
		if err != nil || p.MatchID != "interop-match" || p.Slot != 5 {
			t.Fatalf("GDScript ticket rejected: %+v %v", p, err)
		}
	} else {
		t.Log("no GDScript fixture yet")
	}
	cfg := matchcfg.Config{SimVersion: matchcfg.CurrentSimVersion, Mode: 1, Seed: 42, PlayerCount: 8, GhostCount: 4}
	tk, _ := Sign(Payload{V: 1, Kid: 1, MatchID: "interop-match", UserID: "user-go", Slot: 6, ServerID: "interop-server",
		Cfg: base64.StdEncoding.EncodeToString(cfg.Bytes()), Exp: 4102444800, Nonce: 1}, secret)
	if os.Getenv("WRITE_FIXTURES") == "1" {
		_ = os.WriteFile("../../../testdata/ticket_from_go.txt", []byte(tk+"\n"), 0o644)
	}
}
