package main

// Profile RPCs (Phase 5.4), user session only:
//   profile_get     -> Profile (creates the arena row for older accounts)
//   profile_update  {display_name?, equipped_skin?, equipped_trail?, country?, settings?} -> Profile
// Display names live in Nakama's account and are written through the Nakama
// API (never by SQL); the arena fields are written in one transaction.
// Validation happens before either write.

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/vakiliali79/pacman-backend/nakama/internal/profile"
)

const codeInternal = 13

func userOnly(ctx context.Context) (string, error) {
	uid, _ := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if uid == "" {
		return "", runtime.NewError("user only", codePermissionDenied)
	}
	return uid, nil
}

func loadProfile(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, uid string) (*profile.Profile, error) {
	if err := profile.Ensure(ctx, db, uid); err != nil {
		logger.Error("arena: ensure profile %s: %v", uid, err)
		return nil, runtime.NewError("profile unavailable", codeInternal)
	}
	p, err := profile.Get(ctx, db, uid)
	if err != nil {
		logger.Error("arena: read profile %s: %v", uid, err)
		return nil, runtime.NewError("profile unavailable", codeInternal)
	}
	return withAccount(ctx, logger, nk, p)
}

func withAccount(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, p *profile.Profile) (*profile.Profile, error) {
	acc, err := nk.AccountGetId(ctx, p.UserID)
	if err != nil {
		logger.Error("arena: read account %s: %v", p.UserID, err)
		return nil, runtime.NewError("profile unavailable", codeInternal)
	}
	p.Username = acc.GetUser().GetUsername()
	p.DisplayName = acc.GetUser().GetDisplayName()
	return p, nil
}

func profileJSON(p *profile.Profile) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", runtime.NewError("profile unavailable", codeInternal)
	}
	return string(b), nil
}

func rpcProfileGet(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, _ string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	p, err := loadProfile(ctx, logger, db, nk, uid)
	if err != nil {
		return "", err
	}
	return profileJSON(p)
}

func rpcProfileUpdate(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	u, err := profile.ParseUpdate(payload)
	if err != nil {
		return "", runtime.NewError(err.Error(), codeInvalidArgument)
	}
	if err := profile.Ensure(ctx, db, uid); err != nil {
		logger.Error("arena: ensure profile %s: %v", uid, err)
		return "", runtime.NewError("profile unavailable", codeInternal)
	}
	var p *profile.Profile
	if u.EquippedSkin != nil || u.EquippedTrail != nil || u.Country != nil || u.Settings != nil {
		if p, err = profile.Apply(ctx, db, uid, u); err != nil {
			if profile.IsValidation(err) {
				return "", runtime.NewError(err.Error(), codeInvalidArgument)
			}
			logger.Error("arena: update profile %s: %v", uid, err)
			return "", runtime.NewError("profile unavailable", codeInternal)
		}
	}
	if u.DisplayName != nil {
		// Empty strings mean "unchanged" to AccountUpdateId; the name was
		// validated above (it bypasses the before-update hook).
		if err := nk.AccountUpdateId(ctx, uid, "", nil, *u.DisplayName, "", "", "", ""); err != nil {
			logger.Error("arena: update display name %s: %v", uid, err)
			return "", runtime.NewError("profile unavailable", codeInternal)
		}
	}
	if p == nil {
		if p, err = profile.Get(ctx, db, uid); err != nil {
			return "", runtime.NewError("profile unavailable", codeInternal)
		}
	}
	if p, err = withAccount(ctx, logger, nk, p); err != nil {
		return "", err
	}
	return profileJSON(p)
}
