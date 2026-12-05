package main

// Remote config and minimum client version (Phase 5.5).
//   config_get (user session) -> remote config + sim version + server time.
// Sign-in (device, Google) and session refresh need session var
// "client_version" >= min_client_version; older or missing versions get code
// 9 "client_update_required" / "client_version is required". Offline play
// never asks the server.

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/vakiliali79/pacman-backend/nakama/internal/matchcfg"
	"github.com/vakiliali79/pacman-backend/nakama/internal/remoteconfig"
)

const ClientVersionVar = "client_version"

type configRPC struct {
	cfg *remoteconfig.Config
}

func (c *configRPC) checkVersion(vars map[string]string) error {
	if err := c.cfg.CheckClient(vars[ClientVersionVar]); err != nil {
		return runtime.NewError(err.Error(), codeFailedPrecondition)
	}
	return nil
}

func (c *configRPC) beforeAuthDevice(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, in *api.AuthenticateDeviceRequest) (*api.AuthenticateDeviceRequest, error) {
	if err := c.checkVersion(in.GetAccount().GetVars()); err != nil {
		return nil, err
	}
	return in, nil
}

func (c *configRPC) beforeSessionRefresh(_ context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, in *api.SessionRefreshRequest) (*api.SessionRefreshRequest, error) {
	if err := c.checkVersion(in.GetVars()); err != nil {
		return nil, err
	}
	return in, nil
}

func (c *configRPC) get(ctx context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ string) (string, error) {
	if _, err := userOnly(ctx); err != nil {
		return "", err
	}
	b, err := json.Marshal(struct {
		*remoteconfig.Config
		SimVersion int   `json:"sim_version"`
		ServerTime int64 `json:"server_time"`
	}{c.cfg, matchcfg.CurrentSimVersion, time.Now().Unix()})
	if err != nil {
		return "", runtime.NewError("config unavailable", codeInternal)
	}
	return string(b), nil
}
