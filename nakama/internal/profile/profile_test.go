package profile

import (
	"strings"
	"testing"

	"github.com/vakiliali79/pacman-backend/nakama/internal/auth"
)

func TestParseUpdate(t *testing.T) {
	big := `{"settings":{"k":"` + strings.Repeat("x", MaxSettingsBytes) + `"}}`
	var many strings.Builder
	many.WriteString(`{"settings":{`)
	for i := 0; i <= MaxSettingsKeys; i++ {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`"k` + strings.Repeat("a", i) + `":1`)
	}
	many.WriteString(`}}`)
	cases := []struct {
		payload string
		want    error
	}{
		{`{"display_name":"Pac Runner"}`, nil},
		{`{"equipped_skin":"default","equipped_trail":"none"}`, nil},
		{`{"country":"IR"}`, nil},
		{`{"country":""}`, nil},
		{`{"settings":{"sfx":0.5,"haptics":true}}`, nil},
		{`{"settings":{}}`, nil},
		{`{}`, ErrEmpty},
		{``, ErrPayload},
		{`[]`, ErrPayload},
		{`{"xp":99999}`, ErrPayload},         // server-owned field
		{`{"account_level":50}`, ErrPayload}, // server-owned field
		{`{"unlocked_cosmetics":["gold"]}`, ErrPayload},
		{`{"display_name":"ok name"}{"x":1}`, ErrPayload},
		{`{"display_name":"x"}`, auth.ErrNameLength},
		{`{"display_name":"admin"}`, auth.ErrNameReserved},
		{`{"country":"ir"}`, ErrCountry},
		{`{"country":"IRN"}`, ErrCountry},
		{`{"settings":[1,2]}`, ErrSettings},
		{`{"settings":"x"}`, ErrSettings},
		{`{"settings":null}`, ErrEmpty}, // null means "not given"
		{big, ErrSettings},
		{many.String(), ErrSettings},
		{`{"equipped_skin":""}`, ErrCosmetic},
		{`{"display_name":"` + strings.Repeat("a", MaxRequestBytes) + `"}`, ErrTooLarge},
	}
	for i, c := range cases {
		_, err := ParseUpdate(c.payload)
		if err != c.want {
			t.Errorf("case %d %.60q: got %v, want %v", i, c.payload, err, c.want)
		}
	}
}

func TestCheckCosmetics(t *testing.T) {
	s := func(v string) *string { return &v }
	unlocked := []string{"neon"}
	cases := []struct {
		u    Update
		want error
	}{
		{Update{EquippedSkin: s("default")}, nil},
		{Update{EquippedTrail: s("none")}, nil},
		{Update{EquippedSkin: s("neon")}, nil},
		{Update{EquippedSkin: s("gold")}, ErrCosmetic},
		{Update{EquippedTrail: s("default")}, ErrCosmetic}, // the skin default is not a trail
		{Update{EquippedTrail: s("neon")}, nil},
	}
	for i, c := range cases {
		if got := CheckCosmetics(&c.u, unlocked); got != c.want {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}

func TestIsValidation(t *testing.T) {
	if !IsValidation(ErrCosmetic) || !IsValidation(auth.ErrNameChars) || IsValidation(nil) {
		t.Fatal("IsValidation")
	}
}
