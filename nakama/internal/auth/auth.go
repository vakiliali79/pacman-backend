// Package auth holds the account rules of the arena module (Phase 5.3):
// display-name validation, username policy and the Google-linking audience
// check. Pure functions; the Nakama hooks in main.go call them.
package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	DisplayNameMin = 3
	DisplayNameMax = 20
)

var (
	ErrNameLength    = errors.New("display name must be 3 to 20 characters")
	ErrNameChars     = errors.New("display name may contain letters, digits, spaces and _ - . only")
	ErrNameSpacing   = errors.New("display name must not start or end with a space or contain two spaces in a row")
	ErrNameReserved  = errors.New("display name is reserved")
	ErrUsernameFixed = errors.New("username cannot be changed; set a display name instead")

	ErrGoogleDisabled = errors.New("Google linking is not enabled on this server")
	ErrGoogleToken    = errors.New("malformed Google ID token")
	ErrGoogleAudience = errors.New("Google ID token was not issued for this app")
)

// reserved: case-insensitive substrings no player name may contain (staff
// impersonation). Kept short on purpose; moderation is a later phase.
var reserved = []string{"admin", "moderator", "system", "official", "nakama", "support"}

// ValidateDisplayName returns nil when name is acceptable. Letters of any
// script are allowed; the name is not trimmed or rewritten, only accepted or
// refused, so what the player typed is what others see.
func ValidateDisplayName(name string) error {
	if !utf8.ValidString(name) {
		return ErrNameChars
	}
	n := utf8.RuneCountInString(name)
	if n < DisplayNameMin || n > DisplayNameMax {
		return ErrNameLength
	}
	if strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") || strings.Contains(name, "  ") {
		return ErrNameSpacing
	}
	letters := 0
	for _, r := range name {
		switch {
		case unicode.IsLetter(r):
			letters++
		case unicode.IsDigit(r), r == ' ', r == '_', r == '-', r == '.':
		default:
			return ErrNameChars
		}
	}
	if letters == 0 {
		return ErrNameChars
	}
	low := strings.ToLower(name)
	for _, w := range reserved {
		if strings.Contains(low, w) {
			return ErrNameReserved
		}
	}
	return nil
}

// ParseClientIDs splits the ARENA_GOOGLE_CLIENT_IDS value (comma-separated).
func ParseClientIDs(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// CheckGoogleAudience refuses a Google ID token whose "aud" claim is not one
// of this app's OAuth client IDs, so a token minted for another app cannot be
// linked here. It reads the claims only: the signature, issuer and expiry are
// verified by Nakama when it links the account. An empty allow-list means
// Google linking is switched off.
func CheckGoogleAudience(token string, allowed []string) error {
	if len(allowed) == 0 {
		return ErrGoogleDisabled
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ErrGoogleToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrGoogleToken
	}
	var claims struct {
		Aud json.RawMessage `json:"aud"`
	}
	if json.Unmarshal(raw, &claims) != nil || len(claims.Aud) == 0 {
		return ErrGoogleToken
	}
	// "aud" is a string or an array of strings (RFC 7519 §4.1.3).
	var auds []string
	var one string
	if json.Unmarshal(claims.Aud, &one) == nil {
		auds = []string{one}
	} else if json.Unmarshal(claims.Aud, &auds) != nil {
		return ErrGoogleToken
	}
	for _, a := range auds {
		for _, ok := range allowed {
			if a == ok {
				return nil
			}
		}
	}
	return ErrGoogleAudience
}

// UserIDFromToken reads the "uid" claim of a Nakama session token (no
// verification: used only on a token Nakama has just issued).
func UserIDFromToken(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var c struct {
		UID string `json:"uid"`
	}
	_ = json.Unmarshal(raw, &c)
	return c.UID
}
