// Package tickets issues admission tickets verified by the Arena Server
// (pacman-client src/net/match_ticket.gd). Format:
//
//	base64(payload_json) + "." + base64(HMAC-SHA256(secret, payload_json))
//
// The MAC covers the exact JSON bytes, so key order does not matter.
package tickets

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Payload struct {
	V        int    `json:"v"`
	Kid      int    `json:"kid"`
	MatchID  string `json:"match_id"`
	UserID   string `json:"user_id"`
	Slot     int    `json:"slot"`
	ServerID string `json:"server_id"`
	Cfg      string `json:"cfg"` // base64 MatchConfig bytes
	Exp      int64  `json:"exp"` // unix seconds
	Nonce    int64  `json:"nonce"`
}

// TTL is short: a ticket only has to survive the hop from Nakama to the
// Arena Server. Reconnecting players fetch a fresh one.
const TTL = 60 * time.Second

func Sign(p Payload, secret []byte) (string, error) {
	body, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	return base64.StdEncoding.EncodeToString(body) + "." + base64.StdEncoding.EncodeToString(m.Sum(nil)), nil
}

var ErrInvalid = errors.New("tickets: invalid")

// Verify mirrors the GDScript verifier (used in tests and for interop checks).
func Verify(ticket string, secret []byte, now time.Time) (Payload, error) {
	parts := strings.Split(ticket, ".")
	if len(parts) != 2 {
		return Payload{}, ErrInvalid
	}
	body, err1 := base64.StdEncoding.DecodeString(parts[0])
	mac, err2 := base64.StdEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return Payload{}, ErrInvalid
	}
	m := hmac.New(sha256.New, secret)
	m.Write(body)
	if !hmac.Equal(mac, m.Sum(nil)) {
		return Payload{}, ErrInvalid
	}
	var p Payload
	if err := json.Unmarshal(body, &p); err != nil {
		return Payload{}, ErrInvalid
	}
	if p.Exp < now.Unix() {
		return Payload{}, errors.New("tickets: expired")
	}
	return p, nil
}
