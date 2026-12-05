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
	st, b := call(t, "POST", "/v2/account/authenticate/device?create=true", "basic", map[string]string{"id": id})
	mustOK(t, st, b, &s)
	return s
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
	var acc struct{ User struct{ DisplayName string `json:"display_name"` } }
	st, b = call(t, "GET", "/v2/account", s.Token, nil)
	mustOK(t, st, b, &acc)
	if acc.User.DisplayName != "Pac Runner" {
		t.Fatalf("display name %q", acc.User.DisplayName)
	}
	for name, msg := range map[string]string{
		"ab":           "3 to 20",
		"Pac!":         "letters, digits",
		" Pac":         "start or end",
		"SystemPac":    "reserved",
		"Pac​Man": "letters, digits",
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
		st, b = call(t, "POST", "/v2/account/authenticate/google?create=true", "basic", map[string]string{"token": fakeGoogleToken("any")})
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
