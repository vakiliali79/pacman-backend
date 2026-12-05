//go:build integration

// Package integration runs against a live stack (deploy/scripts/dev_up.sh):
//
//	deploy/scripts/integration_test.sh
//
// Environment: ARENA_API (default http://127.0.0.1:7350), NAKAMA_SERVER_KEY,
// NAKAMA_RUNTIME_HTTP_KEY, ARENA_GOOGLE_CLIENT_IDS (as configured on the
// server). Every run uses fresh random device IDs.
package integration

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

var (
	api       = envOr("ARENA_API", "http://127.0.0.1:7350")
	serverKey = os.Getenv("NAKAMA_SERVER_KEY")
	httpKey   = os.Getenv("NAKAMA_RUNTIME_HTTP_KEY")
	googleIDs = os.Getenv("ARENA_GOOGLE_CLIENT_IDS")
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

type session struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token"`
	Created      bool   `json:"created"`
}

type apiErr struct {
	Status  int
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// call sends a JSON request. auth is "basic" (server key), "" (none) or a
// bearer token. It returns the HTTP status and the body.
func call(t *testing.T, method, path, auth string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, api+path, r)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	switch auth {
	case "basic":
		req.SetBasicAuth(serverKey, "")
	case "":
	default:
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, out
}

func mustOK(t *testing.T, status int, body []byte, into any) {
	t.Helper()
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	if into != nil {
		if err := json.Unmarshal(body, into); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
	}
}

func mustErr(t *testing.T, status int, body []byte, code int, contains string) {
	t.Helper()
	var e apiErr
	_ = json.Unmarshal(body, &e)
	if status == 200 || e.Code != code || !strings.Contains(e.Message, contains) {
		t.Fatalf("want error code %d containing %q, got status %d: %s", code, contains, status, body)
	}
}

func randomDevice() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "itest-" + hex.EncodeToString(b)
}

func deviceAuth(t *testing.T, id string) session {
	t.Helper()
	var s session
	st, b := call(t, "POST", "/v2/account/authenticate/device?create=true", "basic", deviceBody(id, clientVersion))
	mustOK(t, st, b, &s)
	return s
}

// clientVersion is sent as session var "client_version" (min version check).
const clientVersion = "0.5.0"

func deviceBody(id, version string) map[string]any {
	return map[string]any{"id": id, "vars": map[string]string{"client_version": version}}
}

func fakeGoogleToken(aud string) string {
	e := base64.RawURLEncoding.EncodeToString
	return e([]byte(`{"alg":"RS256","kid":"x"}`)) + "." + e([]byte(`{"iss":"https://accounts.google.com","sub":"1","aud":"`+aud+`","exp":4102444800}`)) + "." + e([]byte("not-a-signature"))
}

// --- 5.3: account hooks ---

func TestDeviceAuthIsStable(t *testing.T) {
	id := randomDevice()
	a := deviceAuth(t, id)
	b := deviceAuth(t, id)
	if !a.Created || b.Created {
		t.Fatalf("created flags: first %v, second %v", a.Created, b.Created)
	}
	var acc1, acc2 struct{ User struct{ ID string } }
	st, body := call(t, "GET", "/v2/account", a.Token, nil)
	mustOK(t, st, body, &acc1)
	st, body = call(t, "GET", "/v2/account", b.Token, nil)
	mustOK(t, st, body, &acc2)
	if acc1.User.ID == "" || acc1.User.ID != acc2.User.ID {
		t.Fatalf("same device gave users %q and %q", acc1.User.ID, acc2.User.ID)
	}
}

func TestDisplayNameRules(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	st, b := call(t, "PUT", "/v2/account", s.Token, map[string]any{"display_name": "Pac Runner"})
	mustOK(t, st, b, nil)
	var acc struct {
		User struct {
			DisplayName string `json:"display_name"`
		}
	}
	st, b = call(t, "GET", "/v2/account", s.Token, nil)
	mustOK(t, st, b, &acc)
	if acc.User.DisplayName != "Pac Runner" {
		t.Fatalf("display name %q", acc.User.DisplayName)
	}
	for name, msg := range map[string]string{
		"ab":        "3 to 20",
		"Pac!":      "letters, digits",
		" Pac":      "start or end",
		"SystemPac": "reserved",
		"Pac​Man":   "letters, digits",
	} {
		st, b = call(t, "PUT", "/v2/account", s.Token, map[string]any{"display_name": name})
		mustErr(t, st, b, 3, msg)
	}
	st, b = call(t, "PUT", "/v2/account", s.Token, map[string]any{"username": "newname"})
	mustErr(t, st, b, 3, "username cannot be changed")
}

func TestGoogleLinkPolicy(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	if googleIDs == "" {
		st, b := call(t, "POST", "/v2/account/link/google", s.Token, map[string]string{"token": fakeGoogleToken("any.apps.googleusercontent.com")})
		mustErr(t, st, b, 9, "not enabled")
		st, b = call(t, "POST", "/v2/account/authenticate/google?create=true", "basic", map[string]any{"token": fakeGoogleToken("any"), "vars": map[string]string{"client_version": clientVersion}})
		mustErr(t, st, b, 9, "not enabled")
		return
	}
	ours := strings.Split(googleIDs, ",")[0]
	st, b := call(t, "POST", "/v2/account/link/google", s.Token, map[string]string{"token": fakeGoogleToken("someone-else.apps.googleusercontent.com")})
	mustErr(t, st, b, 7, "not issued for this app")
	// Right audience, forged signature: passes our hook, Nakama must refuse it.
	st, b = call(t, "POST", "/v2/account/link/google", s.Token, map[string]string{"token": fakeGoogleToken(ours)})
	if st == 200 {
		t.Fatalf("forged Google token was linked: %s", b)
	}
	if strings.Contains(string(b), "not issued for this app") || strings.Contains(string(b), "not enabled") {
		t.Fatalf("our hook refused a token with the right audience: %s", b)
	}
	t.Logf("forged token with our audience: status %d %s", st, b)
}

func TestCannotUnlinkLastLogin(t *testing.T) {
	id := randomDevice()
	s := deviceAuth(t, id)
	st, b := call(t, "POST", "/v2/account/unlink/device", s.Token, map[string]string{"id": id})
	if st == 200 {
		t.Fatalf("unlinking the only device succeeded: %s", b)
	}
	deviceAuth(t, id) // the account is still reachable
}

func TestServerOnlyRPCs(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	st, b := call(t, "POST", "/v2/rpc/arena_fleet_status", s.Token, "{}")
	mustErr(t, st, b, 7, "server only")
	st, b = call(t, "POST", "/v2/rpc/arena_fleet_status?unwrap&http_key="+httpKey, "", map[string]any{})
	mustOK(t, st, b, nil)
}

// --- 5.4: profile RPCs ---

type profileResp struct {
	UserID            string          `json:"user_id"`
	Username          string          `json:"username"`
	DisplayName       string          `json:"display_name"`
	AccountLevel      int             `json:"account_level"`
	XP                int64           `json:"xp"`
	EquippedSkin      string          `json:"equipped_skin"`
	EquippedTrail     string          `json:"equipped_trail"`
	UnlockedCosmetics []string        `json:"unlocked_cosmetics"`
	Country           string          `json:"country"`
	Settings          json.RawMessage `json:"settings"`
}

// rpc calls a user RPC; Nakama's HTTP gateway takes the payload as a JSON
// string and returns {"payload": "<json>"}.
func rpc(t *testing.T, token, id string, payload any) (int, []byte, *profileResp) {
	t.Helper()
	b, _ := json.Marshal(payload)
	st, body := call(t, "POST", "/v2/rpc/"+id, token, string(b))
	if st != 200 {
		return st, body, nil
	}
	var wrap struct{ Payload string }
	var p profileResp
	if json.Unmarshal(body, &wrap) != nil || json.Unmarshal([]byte(wrap.Payload), &p) != nil {
		t.Fatalf("decode %s", body)
	}
	return st, body, &p
}

func TestProfileGetDefaults(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	st, b, p := rpc(t, s.Token, "profile_get", map[string]any{})
	if p == nil {
		t.Fatalf("status %d %s", st, b)
	}
	if p.UserID == "" || p.Username == "" || p.AccountLevel != 1 || p.XP != 0 || p.EquippedSkin != "default" ||
		p.EquippedTrail != "none" || len(p.UnlockedCosmetics) != 0 || p.Country != "" || string(p.Settings) != "{}" {
		t.Fatalf("defaults: %+v (settings %s)", p, p.Settings)
	}
}

func TestProfileUpdate(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	st, b, p := rpc(t, s.Token, "profile_update", map[string]any{
		"display_name": "Maze Fox", "country": "DE", "settings": map[string]any{"sfx": 0.4, "haptics": false},
	})
	if p == nil {
		t.Fatalf("status %d %s", st, b)
	}
	if p.DisplayName != "Maze Fox" || p.Country != "DE" || string(p.Settings) != `{"sfx":0.4,"haptics":false}` {
		t.Fatalf("after update: %+v settings %s", p, p.Settings)
	}
	_, _, g := rpc(t, s.Token, "profile_get", map[string]any{})
	if g.DisplayName != "Maze Fox" || g.Country != "DE" || string(g.Settings) != string(p.Settings) {
		t.Fatalf("profile_get after update: %+v", g)
	}
	// Name only: arena fields untouched. Then clear the country.
	_, _, p = rpc(t, s.Token, "profile_update", map[string]any{"display_name": "Maze Fox 2"})
	if p.DisplayName != "Maze Fox 2" || p.Country != "DE" {
		t.Fatalf("name-only update: %+v", p)
	}
	_, _, p = rpc(t, s.Token, "profile_update", map[string]any{"country": ""})
	if p.Country != "" || p.DisplayName != "Maze Fox 2" {
		t.Fatalf("clear country: %+v", p)
	}
}

func TestProfileUpdateRefused(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	rpc(t, s.Token, "profile_update", map[string]any{"country": "FR"})
	for _, c := range []struct {
		payload any
		msg     string
	}{
		{map[string]any{"xp": 100000}, "bad payload"},
		{map[string]any{"account_level": 99}, "bad payload"},
		{map[string]any{"unlocked_cosmetics": []string{"gold"}}, "bad payload"},
		{map[string]any{"country": "DE", "equipped_skin": "gold"}, "not unlocked"}, // nothing applied
		{map[string]any{"country": "de"}, "country"},
		{map[string]any{"display_name": "Moderator"}, "reserved"},
		{map[string]any{"settings": []int{1}}, "settings"},
		{map[string]any{"settings": map[string]string{"k": strings.Repeat("x", 2100)}}, "settings"},
		{map[string]any{}, "nothing to update"},
	} {
		st, b, _ := rpc(t, s.Token, "profile_update", c.payload)
		mustErr(t, st, b, 3, c.msg)
	}
	_, _, p := rpc(t, s.Token, "profile_get", map[string]any{})
	if p.Country != "FR" || p.XP != 0 || p.AccountLevel != 1 || p.EquippedSkin != "default" {
		t.Fatalf("refused updates changed the profile: %+v", p)
	}
}

func TestProfileRPCsNeedUser(t *testing.T) {
	for _, id := range []string{"profile_get", "profile_update"} {
		st, b := call(t, "POST", "/v2/rpc/"+id+"?unwrap&http_key="+httpKey, "", map[string]any{"country": "DE"})
		mustErr(t, st, b, 7, "user only")
		st, b = call(t, "POST", "/v2/rpc/"+id, "", "{}")
		if st != 401 {
			t.Fatalf("%s without auth: status %d %s", id, st, b)
		}
	}
}

// exp reads a token's "exp" claim (no verification).
func exp(t *testing.T, token string) int64 {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("bad token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Exp int64 `json:"exp"`
	}
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Exp == 0 {
		t.Fatalf("bad token claims")
	}
	return c.Exp
}

func TestSessionRefresh(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	if exp(t, s.RefreshToken) <= exp(t, s.Token) {
		t.Fatalf("refresh token expires (%d) before the session token (%d)", exp(t, s.RefreshToken), exp(t, s.Token))
	}
	var r session
	st, b := call(t, "POST", "/v2/account/session/refresh", "basic", map[string]any{"token": s.RefreshToken, "vars": map[string]string{"client_version": clientVersion}})
	mustOK(t, st, b, &r)
	// Tokens issued in the same second are identical (same claims), so the
	// check is that the refreshed token is valid, not that it differs.
	if r.Token == "" || r.RefreshToken == "" {
		t.Fatalf("refresh gave no tokens: %s", b)
	}
	if _, body, p := rpc(t, r.Token, "profile_get", map[string]any{}); p == nil {
		t.Fatalf("refreshed token rejected: %s", body)
	}
	st, b = call(t, "POST", "/v2/account/session/refresh", "basic", map[string]any{"token": "garbage", "vars": map[string]string{"client_version": clientVersion}})
	if st == 200 {
		t.Fatalf("garbage refresh token accepted: %s", b)
	}
}

// --- 5.5: remote config and minimum client version ---

func TestConfigGet(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	st, b := call(t, "POST", "/v2/rpc/config_get", s.Token, "{}")
	mustOK(t, st, b, nil)
	var wrap struct{ Payload string }
	var c struct {
		MinClientVersion string          `json:"min_client_version"`
		Features         map[string]bool `json:"features"`
		SimVersion       int             `json:"sim_version"`
		ServerTime       int64           `json:"server_time"`
	}
	if json.Unmarshal(b, &wrap) != nil || json.Unmarshal([]byte(wrap.Payload), &c) != nil {
		t.Fatalf("decode %s", b)
	}
	if c.MinClientVersion == "" || c.SimVersion != 4 || c.ServerTime == 0 || c.Features == nil {
		t.Fatalf("config: %s", wrap.Payload)
	}
	if c.Features["google_link"] {
		t.Fatal("google_link must be off (D4)")
	}
}

func TestMinClientVersion(t *testing.T) {
	id := randomDevice()
	for _, c := range []struct {
		body any
		msg  string
	}{
		{deviceBody(id, "0.4.1"), "client_update_required"},
		{deviceBody(id, "garbage"), "client_version is required"},
		{map[string]any{"id": id}, "client_version is required"},
	} {
		st, b := call(t, "POST", "/v2/account/authenticate/device?create=true", "basic", c.body)
		mustErr(t, st, b, 9, c.msg)
	}
	s := deviceAuth(t, id) // 0.5.0 is allowed
	st, b := call(t, "POST", "/v2/account/session/refresh", "basic", map[string]any{"token": s.RefreshToken, "vars": map[string]string{"client_version": "0.4.1"}})
	mustErr(t, st, b, 9, "client_update_required")
	st, b = call(t, "POST", "/v2/account/session/refresh", "basic", map[string]any{"token": s.RefreshToken})
	mustErr(t, st, b, 9, "client_version is required")
	st, b = call(t, "POST", "/v2/account/authenticate/device?create=true", "basic", deviceBody(id, "0.5.0-phase5"))
	mustOK(t, st, b, nil)
}
