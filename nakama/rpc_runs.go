package main

// Phase 7 run and progression RPCs (pacman-client docs/phase7-plan.md):
//   run_submit    (user)    {run_id, mode, sim_version, bot_skill, claimed_score, replay} -> run status
//   run_status    (user)    {run_ids: [...]} -> {runs: [...]}
//   progress_get  (user)    {} -> level, XP, daily cap, stats per mode, achievements, pending runs
//   run_claim     (server)  {} -> {run: null | {run_id, attempt, mode, bot_skill, replay}}
//   run_verdict   (server)  {run_id, attempt, ok, error, sim_version, result} -> outcome
// XP, stats and achievements are written only by run_verdict, which only the
// verifier can call (runtime http_key; user sessions are refused).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/vakiliali79/pacman-backend/nakama/internal/runs"
)

const (
	codeNotFound          = 5
	codeAlreadyExists     = 6
	codeResourceExhausted = 8
)

func jsonOut(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", runtime.NewError("internal error", codeInternal)
	}
	return string(b), nil
}

func runsError(logger runtime.Logger, what string, err error) error {
	switch {
	case runs.IsValidation(err):
		return runtime.NewError(err.Error(), codeInvalidArgument)
	case errors.Is(err, runs.ErrDuplicate), errors.Is(err, runs.ErrRunIDTaken):
		return runtime.NewError(err.Error(), codeAlreadyExists)
	case errors.Is(err, runs.ErrRateLimited):
		return runtime.NewError(err.Error(), codeResourceExhausted)
	case errors.Is(err, runs.ErrNoRun):
		return runtime.NewError(err.Error(), codeNotFound)
	case errors.Is(err, runs.ErrStale):
		return runtime.NewError(err.Error(), codeFailedPrecondition)
	}
	logger.Error("arena: %s: %v", what, err)
	return runtime.NewError("unavailable", codeInternal)
}

func rpcRunSubmit(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, payload string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	s, err := runs.ParseSubmit(payload)
	if err != nil {
		return "", runsError(logger, "run_submit", err)
	}
	st, err := runs.SubmitRun(ctx, db, uid, s)
	if err != nil {
		return "", runsError(logger, "run_submit", err)
	}
	return jsonOut(st)
}

func rpcRunStatus(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, payload string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	var p struct {
		RunIDs []string `json:"run_ids"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return "", runtime.NewError("bad payload", codeInvalidArgument)
	}
	list, err := runs.Statuses(ctx, db, uid, p.RunIDs)
	if err != nil {
		return "", runsError(logger, "run_status", err)
	}
	return jsonOut(map[string]any{"runs": list})
}

func rpcProgressGet(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, _ string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	p, err := runs.GetProgress(ctx, db, uid, time.Now())
	if err != nil {
		return "", runsError(logger, "progress_get", err)
	}
	return jsonOut(p)
}

func rpcRunClaim(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, _ string) (string, error) {
	if err := serverOnly(ctx); err != nil {
		return "", err
	}
	c, err := runs.Claim(ctx, db)
	if err != nil {
		return "", runsError(logger, "run_claim", err)
	}
	return jsonOut(map[string]any{"run": c})
}

func rpcRunVerdict(ctx context.Context, logger runtime.Logger, db *sql.DB, _ runtime.NakamaModule, payload string) (string, error) {
	if err := serverOnly(ctx); err != nil {
		return "", err
	}
	v, err := runs.ParseVerdict(payload)
	if err != nil {
		return "", runtime.NewError("bad payload", codeInvalidArgument)
	}
	out, err := runs.ApplyVerdict(ctx, db, v, time.Now())
	if err != nil {
		return "", runsError(logger, "run_verdict", err)
	}
	if out.Status == "rejected" {
		logger.Warn("arena: run %s rejected: %s", v.RunID, out.Reason)
	}
	return jsonOut(out)
}
