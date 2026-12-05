package main

// Account hooks (Phase 5.3):
//   - after device / Google authentication: make sure the arena profile row
//     exists (idempotent; profile_get also creates it for older accounts);
//   - before account update: display-name rules, username is not changeable;
//   - before device / Google authentication and session refresh: minimum
//     client version (rpc_config.go);
//   - before Google link / Google authentication: the ID token must be for
//     one of ARENA_GOOGLE_CLIENT_IDS (empty: Google is switched off).
// Unlinking the last login method is refused by Nakama itself (checked in
// the integration test).

import (
	"context"
	"database/sql"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/vakiliali79/pacman-backend/nakama/internal/auth"
	"github.com/vakiliali79/pacman-backend/nakama/internal/profile"
)

const (
	codeInvalidArgument    = 3
	codePermissionDenied   = 7
	codeFailedPrecondition = 9
)

type accountHooks struct {
	googleClientIDs []string
	cfg             *configRPC
}

func registerAccountHooks(initializer runtime.Initializer, env map[string]string, cfg *configRPC) error {
	h := &accountHooks{googleClientIDs: auth.ParseClientIDs(env["ARENA_GOOGLE_CLIENT_IDS"]), cfg: cfg}
	if err := initializer.RegisterBeforeAuthenticateDevice(cfg.beforeAuthDevice); err != nil {
		return err
	}
	if err := initializer.RegisterBeforeSessionRefresh(cfg.beforeSessionRefresh); err != nil {
		return err
	}
	if err := initializer.RegisterAfterAuthenticateDevice(h.afterAuthDevice); err != nil {
		return err
	}
	if err := initializer.RegisterAfterAuthenticateGoogle(h.afterAuthGoogle); err != nil {
		return err
	}
	if err := initializer.RegisterBeforeAuthenticateGoogle(h.beforeAuthGoogle); err != nil {
		return err
	}
	if err := initializer.RegisterBeforeLinkGoogle(h.beforeLinkGoogle); err != nil {
		return err
	}
	return initializer.RegisterBeforeUpdateAccount(h.beforeUpdateAccount)
}

func ensureProfile(ctx context.Context, logger runtime.Logger, db *sql.DB, s *api.Session) error {
	uid, _ := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if uid == "" && s != nil {
		uid = auth.UserIDFromToken(s.Token)
	}
	if uid == "" {
		logger.Error("arena: after-auth hook without a user id")
		return nil
	}
	if err := profile.Ensure(ctx, db, uid); err != nil {
		logger.Error("arena: create profile for %s: %v", uid, err)
		return err
	}
	return nil
}

func (h *accountHooks) afterAuthDevice(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, out *api.Session, _ *api.AuthenticateDeviceRequest) error {
	return ensureProfile(ctx, logger, db, out)
}

func (h *accountHooks) afterAuthGoogle(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, out *api.Session, _ *api.AuthenticateGoogleRequest) error {
	return ensureProfile(ctx, logger, db, out)
}

func (h *accountHooks) googleError(err error) error {
	switch err {
	case nil:
		return nil
	case auth.ErrGoogleDisabled:
		return runtime.NewError(err.Error(), codeFailedPrecondition)
	case auth.ErrGoogleAudience:
		return runtime.NewError(err.Error(), codePermissionDenied)
	default:
		return runtime.NewError(err.Error(), codeInvalidArgument)
	}
}

func (h *accountHooks) beforeAuthGoogle(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, in *api.AuthenticateGoogleRequest) (*api.AuthenticateGoogleRequest, error) {
	if in.GetAccount() == nil {
		return nil, runtime.NewError("missing account", codeInvalidArgument)
	}
	if err := h.cfg.checkVersion(in.GetAccount().GetVars()); err != nil {
		return nil, err
	}
	if err := h.googleError(auth.CheckGoogleAudience(in.GetAccount().GetToken(), h.googleClientIDs)); err != nil {
		return nil, err
	}
	return in, nil
}

func (h *accountHooks) beforeLinkGoogle(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, in *api.LinkGoogleRequest) (*api.LinkGoogleRequest, error) {
	if in.GetAccount() == nil {
		return nil, runtime.NewError("missing account", codeInvalidArgument)
	}
	if err := h.googleError(auth.CheckGoogleAudience(in.GetAccount().GetToken(), h.googleClientIDs)); err != nil {
		return nil, err
	}
	return in, nil
}

func (h *accountHooks) beforeUpdateAccount(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, in *api.UpdateAccountRequest) (*api.UpdateAccountRequest, error) {
	if in.GetUsername() != nil {
		return nil, runtime.NewError(auth.ErrUsernameFixed.Error(), codeInvalidArgument)
	}
	if dn := in.GetDisplayName(); dn != nil {
		if err := auth.ValidateDisplayName(dn.GetValue()); err != nil {
			return nil, runtime.NewError(err.Error(), codeInvalidArgument)
		}
	}
	return in, nil
}
