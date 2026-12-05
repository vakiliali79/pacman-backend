// Package profile implements the arena player profile (Phase 5.4): request
// validation (pure, unit-tested) and the arena.player_profile queries.
package profile

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/vakiliali79/pacman-backend/nakama/internal/auth"
)

const (
	MaxRequestBytes  = 4096
	MaxSettingsBytes = 2048
	MaxSettingsKeys  = 32

	DefaultSkin  = "default"
	DefaultTrail = "none"
)

// Profile is what profile_get and profile_update return.
type Profile struct {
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
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
}

// Update is the profile_update payload. Every field is optional; only the
// fields present change. Anything else (xp, level, unlocks, ...) is refused.
type Update struct {
	DisplayName   *string         `json:"display_name,omitempty"`
	EquippedSkin  *string         `json:"equipped_skin,omitempty"`
	EquippedTrail *string         `json:"equipped_trail,omitempty"`
	Country       *string         `json:"country,omitempty"`  // ISO 3166-1 alpha-2, "" clears
	Settings      json.RawMessage `json:"settings,omitempty"` // JSON object, replaces the stored one
}

var (
	ErrPayload  = errors.New("bad payload")
	ErrTooLarge = errors.New("payload too large")
	ErrEmpty    = errors.New("nothing to update")
	ErrCountry  = errors.New("country must be two capital letters (ISO 3166-1 alpha-2) or empty")
	ErrSettings = fmt.Errorf("settings must be a JSON object of at most %d bytes and %d keys", MaxSettingsBytes, MaxSettingsKeys)
	ErrCosmetic = errors.New("cosmetic is not unlocked")
)

// ParseUpdate decodes and validates a profile_update payload. Cosmetic
// ownership needs the stored profile and is checked by CheckCosmetics.
func ParseUpdate(payload string) (*Update, error) {
	if len(payload) > MaxRequestBytes {
		return nil, ErrTooLarge
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(payload)))
	dec.DisallowUnknownFields()
	var u Update
	if err := dec.Decode(&u); err != nil || dec.More() {
		return nil, ErrPayload
	}
	if string(u.Settings) == "null" {
		u.Settings = nil
	}
	if u.DisplayName == nil && u.EquippedSkin == nil && u.EquippedTrail == nil && u.Country == nil && u.Settings == nil {
		return nil, ErrEmpty
	}
	if u.DisplayName != nil {
		if err := auth.ValidateDisplayName(*u.DisplayName); err != nil {
			return nil, err
		}
	}
	if u.Country != nil && *u.Country != "" {
		c := *u.Country
		if len(c) != 2 || c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z' {
			return nil, ErrCountry
		}
	}
	if u.Settings != nil {
		if len(u.Settings) > MaxSettingsBytes {
			return nil, ErrSettings
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(u.Settings, &obj) != nil || obj == nil || len(obj) > MaxSettingsKeys {
			return nil, ErrSettings
		}
	}
	for _, s := range []*string{u.EquippedSkin, u.EquippedTrail} {
		if s != nil && (len(*s) == 0 || len(*s) > 64) {
			return nil, ErrCosmetic
		}
	}
	return &u, nil
}

// CheckCosmetics: a skin or trail may be equipped if it is the default or
// unlocked.
func CheckCosmetics(u *Update, unlocked []string) error {
	owns := func(id, def string) bool {
		if id == def {
			return true
		}
		for _, x := range unlocked {
			if x == id {
				return true
			}
		}
		return false
	}
	if u.EquippedSkin != nil && !owns(*u.EquippedSkin, DefaultSkin) {
		return ErrCosmetic
	}
	if u.EquippedTrail != nil && !owns(*u.EquippedTrail, DefaultTrail) {
		return ErrCosmetic
	}
	return nil
}

// Ensure creates the profile row if it does not exist yet.
func Ensure(ctx context.Context, db *sql.DB, userID string) error {
	_, err := db.ExecContext(ctx, `INSERT INTO arena.player_profile (user_id) VALUES ($1) ON CONFLICT DO NOTHING`, userID)
	return err
}

const selectCols = `user_id, account_level, xp, equipped_skin, equipped_trail,
	array_to_json(unlocked_cosmetics), coalesce(country, ''), settings, created_at, updated_at`

type rowScanner interface{ Scan(...any) error }

func scan(r rowScanner) (*Profile, error) {
	var p Profile
	var unlocked []byte
	var settings []byte
	if err := r.Scan(&p.UserID, &p.AccountLevel, &p.XP, &p.EquippedSkin, &p.EquippedTrail,
		&unlocked, &p.Country, &settings, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(unlocked, &p.UnlockedCosmetics); err != nil {
		return nil, err
	}
	if p.UnlockedCosmetics == nil {
		p.UnlockedCosmetics = []string{}
	}
	p.Settings = json.RawMessage(settings)
	return &p, nil
}

// Get reads the profile row (call Ensure first).
func Get(ctx context.Context, db *sql.DB, userID string) (*Profile, error) {
	return scan(db.QueryRowContext(ctx, `SELECT `+selectCols+` FROM arena.player_profile WHERE user_id = $1`, userID))
}

// Apply writes the arena fields of u in one transaction, with the row locked
// so the cosmetic check and the write see the same unlocked set.
func Apply(ctx context.Context, db *sql.DB, userID string, u *Update) (*Profile, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	cur, err := scan(tx.QueryRowContext(ctx, `SELECT `+selectCols+` FROM arena.player_profile WHERE user_id = $1 FOR UPDATE`, userID))
	if err != nil {
		return nil, err
	}
	if err := CheckCosmetics(u, cur.UnlockedCosmetics); err != nil {
		return nil, err
	}
	var country any // nil keeps, "" clears (NULL), else the code
	if u.Country != nil {
		country = *u.Country
	}
	var settings any
	if u.Settings != nil {
		settings = string(u.Settings)
	}
	p, err := scan(tx.QueryRowContext(ctx, `UPDATE arena.player_profile SET
			equipped_skin  = coalesce($2, equipped_skin),
			equipped_trail = coalesce($3, equipped_trail),
			country        = CASE WHEN $4::text IS NULL THEN country ELSE nullif($4::text, '') END,
			settings       = coalesce($5::jsonb, settings),
			updated_at     = now()
		WHERE user_id = $1 RETURNING `+selectCols,
		userID, u.EquippedSkin, u.EquippedTrail, country, settings))
	if err != nil {
		return nil, err
	}
	return p, tx.Commit()
}

// IsValidation tells request errors (code 3) from internal ones.
func IsValidation(err error) bool {
	for _, e := range []error{ErrPayload, ErrTooLarge, ErrEmpty, ErrCountry, ErrSettings, ErrCosmetic,
		auth.ErrNameLength, auth.ErrNameChars, auth.ErrNameSpacing, auth.ErrNameReserved} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
