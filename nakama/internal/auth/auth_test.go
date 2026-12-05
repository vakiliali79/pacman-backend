package auth

import (
	"encoding/base64"
	"testing"
)

func TestValidateDisplayName(t *testing.T) {
	cases := []struct {
		name string
		want error
	}{
		{"Ali", nil},
		{"pac_runner-7", nil},
		{"J. Doe", nil},
		{"علی ۷", nil}, // any script, including its digits
		{"Ábel", nil},
		{"ab", ErrNameLength},
		{"abcdefghijklmnopqrstu", ErrNameLength}, // 21
		{"abcdefghijklmnopqrst", nil},            // 20
		{" Ali", ErrNameSpacing},
		{"Ali ", ErrNameSpacing},
		{"A  li", ErrNameSpacing},
		{"Ali!", ErrNameChars},
		{"Ali​", ErrNameChars}, // zero-width space
		{"Ali\n", ErrNameChars},
		{"1234", ErrNameChars}, // needs a letter
		{"---", ErrNameChars},
		{"TheAdmin", ErrNameReserved},
		{"Official Pac", ErrNameReserved},
		{"\xff\xfeab", ErrNameChars},
	}
	for _, c := range cases {
		if got := ValidateDisplayName(c.name); got != c.want {
			t.Errorf("ValidateDisplayName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestParseClientIDs(t *testing.T) {
	got := ParseClientIDs(" a.apps , ,b.apps,")
	if len(got) != 2 || got[0] != "a.apps" || got[1] != "b.apps" {
		t.Fatalf("got %q", got)
	}
	if ParseClientIDs("") != nil {
		t.Fatal("empty must give nil")
	}
}

func jwt(payload string) string {
	e := base64.RawURLEncoding.EncodeToString
	return e([]byte(`{"alg":"RS256"}`)) + "." + e([]byte(payload)) + ".sig"
}

func TestCheckGoogleAudience(t *testing.T) {
	ids := []string{"ours.apps.googleusercontent.com"}
	cases := []struct {
		token   string
		allowed []string
		want    error
	}{
		{jwt(`{"aud":"ours.apps.googleusercontent.com"}`), ids, nil},
		{jwt(`{"aud":["x","ours.apps.googleusercontent.com"]}`), ids, nil},
		{jwt(`{"aud":"theirs.apps.googleusercontent.com"}`), ids, ErrGoogleAudience},
		{jwt(`{"aud":"ours.apps.googleusercontent.com"}`), nil, ErrGoogleDisabled},
		{jwt(`{"sub":"1"}`), ids, ErrGoogleToken},
		{jwt(`{"aud":5}`), ids, ErrGoogleToken},
		{"not-a-jwt", ids, ErrGoogleToken},
		{"a.!!!.c", ids, ErrGoogleToken},
	}
	for i, c := range cases {
		if got := CheckGoogleAudience(c.token, c.allowed); got != c.want {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}

func TestUserIDFromToken(t *testing.T) {
	if got := UserIDFromToken(jwt(`{"uid":"u-1","usn":"x"}`)); got != "u-1" {
		t.Fatalf("got %q", got)
	}
	if UserIDFromToken("bad") != "" {
		t.Fatal("bad token must give empty")
	}
}
