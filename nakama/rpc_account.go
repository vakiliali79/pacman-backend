package main

// Phase 7 account RPCs, user session only (pacman-client docs/phase7-plan.md):
//   account_transfer_create  {} -> {code, expires_at}
//   account_transfer_claim   {code} -> {ok, user_id}
//       The calling device leaves its own (empty) account and is linked to
//       the code's account; the client signs in again with the same device.
//   account_delete           {confirm: "DELETE"} -> {ok}
// A claim never discards progress: the caller's account must have no XP,
// runs, stats, achievements, friends or other login methods.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/vakiliali79/pacman-backend/nakama/internal/account"
	"github.com/vakiliali79/pacman-backend/nakama/internal/runs"
)

func rpcTransferCreate(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, _ string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	code, exp, err := account.Create(ctx, db, uid, time.Now())
	if errors.Is(err, account.ErrRateLimited) {
		return "", runtime.NewError(err.Error(), codeResourceExhausted)
	}
	if err != nil {
		logger.Error("arena: transfer code for %s: %v", uid, err)
		return "", runtime.NewError("unavailable", codeInternal)
	}
	return jsonOut(map[string]any{"code": code, "expires_at": exp, "ttl_s": int(account.CodeTTL.Seconds())})
}

// claimRefusal: the caller's account cannot be replaced.
func claimRefusal(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, uid string) (deviceID string, reason string, err error) {
	acc, err := nk.AccountGetId(ctx, uid)
	if err != nil {
		return "", "", err
	}
	if len(acc.GetDevices()) != 1 || acc.GetEmail() != "" || acc.GetCustomId() != "" || acc.GetUser().GetGoogleId() != "" ||
		acc.GetUser().GetFacebookId() != "" || acc.GetUser().GetAppleId() != "" || acc.GetUser().GetSteamId() != "" ||
		acc.GetUser().GetGamecenterId() != "" || acc.GetUser().GetFacebookInstantGameId() != "" {
		return "", "account_not_empty", nil
	}
	has, err := runs.HasProgress(ctx, db, uid)
	if err != nil {
		return "", "", err
	}
	if has {
		return "", "account_not_empty", nil
	}
	friends, _, err := nk.FriendsList(ctx, uid, 1, nil, "")
	if err != nil {
		return "", "", err
	}
	if len(friends) > 0 {
		return "", "account_not_empty", nil
	}
	return acc.GetDevices()[0].GetId(), "", nil
}

func rpcTransferClaim(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	var p struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil || len(p.Code) > 32 {
		return "", runtime.NewError("bad payload", codeInvalidArgument)
	}
	internal := func(what string, err error) (string, error) {
		logger.Error("arena: transfer claim by %s: %s: %v", uid, what, err)
		return "", runtime.NewError("unavailable", codeInternal)
	}
	failed, err := account.FailedClaims(ctx, db, uid)
	if err != nil {
		return internal("count", err)
	}
	if failed >= account.MaxClaimsHour {
		return "", runtime.NewError("rate_limited", codeResourceExhausted)
	}
	fail := func(reason string) (string, error) {
		if err := account.Audit(ctx, db, uid, "transfer_claim_failed", 1, `{"reason":"`+reason+`"}`); err != nil {
			logger.Error("arena: audit: %v", err)
		}
		return "", runtime.NewError(reason, codeFailedPrecondition)
	}
	deviceID, refusal, err := claimRefusal(ctx, logger, db, nk, uid)
	if err != nil {
		return internal("check caller", err)
	}
	if refusal != "" {
		return fail(refusal)
	}
	target, err := account.Consume(ctx, db, p.Code, time.Now())
	if errors.Is(err, account.ErrCode) {
		return fail("invalid_code")
	}
	if err != nil {
		return internal("consume", err)
	}
	release := func() {
		if err := account.Release(ctx, db, p.Code); err != nil {
			logger.Error("arena: release transfer code: %v", err)
		}
	}
	if target == uid {
		release()
		return fail("same_account")
	}
	tacc, err := nk.AccountGetId(ctx, target)
	if err != nil {
		release()
		return internal("read target", err)
	}
	if len(tacc.GetDevices()) >= account.MaxDevices {
		release()
		return fail("too_many_devices")
	}
	// The device can belong to one account only: the caller's empty
	// account goes first (its device link with it), then the device is
	// linked to the code's account.
	if err := nk.AccountDeleteId(ctx, uid, false); err != nil {
		release()
		return internal("delete empty account", err)
	}
	if err := nk.LinkDevice(ctx, target, deviceID); err != nil {
		// The empty account is gone and the device is unlinked: the next
		// sign-in creates a new empty account. Nothing with progress is lost.
		return internal("link device", err)
	}
	if err := account.Audit(ctx, db, target, "account_device_added", 1, `{"via":"transfer_code"}`); err != nil {
		logger.Error("arena: audit: %v", err)
	}
	logger.Info("arena: device moved to account %s by transfer code", target)
	return jsonOut(map[string]any{"ok": true, "user_id": target})
}

func rpcAccountDelete(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	var p struct {
		Confirm string `json:"confirm"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil || p.Confirm != "DELETE" {
		return "", runtime.NewError(`confirm must be "DELETE"`, codeInvalidArgument)
	}
	// Replays have no user column; the rest of the arena rows follow the
	// account by ON DELETE CASCADE (audit rows keep no user: SET NULL).
	if err := runs.DeleteReplays(ctx, db, uid); err != nil {
		logger.Error("arena: delete replays of %s: %v", uid, err)
		return "", runtime.NewError("unavailable", codeInternal)
	}
	if err := nk.AccountDeleteId(ctx, uid, false); err != nil {
		logger.Error("arena: delete account %s: %v", uid, err)
		return "", runtime.NewError("unavailable", codeInternal)
	}
	logger.Info("arena: account deleted on request")
	return `{"ok":true}`, nil
}
