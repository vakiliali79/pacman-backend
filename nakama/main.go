// Package main is the "arena" Nakama Go runtime module.
//
// Responsibilities in Phase 0 (orchestration prototype, docs/05 + 10):
//   - arena_server_heartbeat (server-to-server): Arena Servers register/refresh.
//   - MatchmakerMatched hook: allocate an Arena Server, sign one ticket per
//     player, notify players with {host, port, ticket}.
//   - arena_get_active_match (client): reconnection lookup + fresh ticket.
//   - arena_match_ended (server-to-server): release the allocation.
//   - arena_fleet_status (server-to-server): operator view.
//   - sweeper goroutine: dead servers / never-started matches -> abort notices.
//
// Phase 5: profiles, remote config, account hooks. Phase 7: verified offline
// runs (XP, levels, stats, achievements), account transfer and deletion,
// friends (rpc_runs.go, rpc_account.go, rpc_social.go).
// Online result ingestion and ratings: later phases.
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/vakiliali79/pacman-backend/nakama/internal/fleet"
	"github.com/vakiliali79/pacman-backend/nakama/internal/matchcfg"
	"github.com/vakiliali79/pacman-backend/nakama/internal/remoteconfig"
	"github.com/vakiliali79/pacman-backend/nakama/internal/tickets"
)

const (
	NotifyMatchReady   = 100
	NotifyMatchAborted = 101
	SimVersion         = matchcfg.CurrentSimVersion
)

type module struct {
	reg    *fleet.Registry
	secret []byte
	mu     sync.Mutex
	// active match per user (reconnection); match -> users (abort notices)
	userMatch  map[string]activeMatch
	matchUsers map[string][]string
}

type activeMatch struct {
	MatchID string
	Slot    int
	Cfg     string
}

func InitModule(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, initializer runtime.Initializer) error {
	env, _ := ctx.Value(runtime.RUNTIME_CTX_ENV).(map[string]string)
	secret := env["ARENA_TICKET_SECRET"]
	if secret == "" {
		return errors.New("arena: runtime env ARENA_TICKET_SECRET is required")
	}
	m := &module{reg: fleet.NewRegistry(nil), secret: []byte(secret), userMatch: map[string]activeMatch{}, matchUsers: map[string][]string{}}
	for name, fn := range map[string]func(context.Context, runtime.Logger, *sql.DB, runtime.NakamaModule, string) (string, error){
		"arena_server_heartbeat": m.rpcHeartbeat,
		"arena_match_ended":      m.rpcMatchEnded,
		"arena_fleet_status":     m.rpcFleetStatus,
		"arena_get_active_match": m.rpcGetActiveMatch,
		"profile_get":            rpcProfileGet,
		"profile_update":         rpcProfileUpdate,
		// Phase 7: runs and progression
		"run_submit":   rpcRunSubmit,
		"run_status":   rpcRunStatus,
		"progress_get": rpcProgressGet,
		"run_claim":    rpcRunClaim,
		"run_verdict":  rpcRunVerdict,
		// Phase 7: accounts
		"account_transfer_create": rpcTransferCreate,
		"account_transfer_claim":  rpcTransferClaim,
		"account_delete":          rpcAccountDelete,
		// Phase 7: friends
		"friend_list":    rpcFriendList,
		"friend_add":     rpcFriendAdd,
		"friend_remove":  rpcFriendRemove,
		"friend_block":   rpcFriendBlock,
		"friend_profile": rpcFriendProfile,
	} {
		if err := initializer.RegisterRpc(name, fn); err != nil {
			return err
		}
	}
	if err := initializer.RegisterMatchmakerMatched(m.onMatched); err != nil {
		return err
	}
	rc, err := remoteconfig.Load(env["ARENA_REMOTE_CONFIG"])
	if err != nil {
		return err // refuse to start with a missing or invalid config
	}
	cfg := &configRPC{cfg: rc}
	if err := initializer.RegisterRpc("config_get", cfg.get); err != nil {
		return err
	}
	if err := registerAccountHooks(initializer, env, cfg); err != nil {
		return err
	}
	go m.sweeper(logger, nk)
	logger.Info("arena module loaded (min client %s)", rc.MinClientVersion)
	return nil
}

// serverOnly rejects calls made with a user session; server-to-server calls
// use the runtime http_key and carry no user id.
func serverOnly(ctx context.Context) error {
	if uid, _ := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string); uid != "" {
		return runtime.NewError("server only", 7)
	}
	return nil
}

func (m *module) rpcHeartbeat(ctx context.Context, logger runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, payload string) (string, error) {
	if err := serverOnly(ctx); err != nil {
		return "", err
	}
	var hb fleet.Heartbeat
	if err := json.Unmarshal([]byte(payload), &hb); err != nil {
		return "", runtime.NewError("bad payload", 3)
	}
	if err := m.reg.OnHeartbeat(hb); err != nil {
		return "", runtime.NewError(err.Error(), 3)
	}
	return `{"ok":true,"heartbeat_every_s":5}`, nil
}

func (m *module) rpcMatchEnded(ctx context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, payload string) (string, error) {
	if err := serverOnly(ctx); err != nil {
		return "", err
	}
	var p struct {
		MatchID string `json:"match_id"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil || p.MatchID == "" {
		return "", runtime.NewError("bad payload", 3)
	}
	m.reg.MatchEnded(p.MatchID)
	m.forget(p.MatchID)
	return `{"ok":true}`, nil
}

func (m *module) rpcFleetStatus(ctx context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ string) (string, error) {
	if err := serverOnly(ctx); err != nil {
		return "", err
	}
	b, _ := json.Marshal(m.reg.Snapshot())
	return string(b), nil
}

// rpcGetActiveMatch lets a client that lost its connection (app restart,
// network change) find its match and get a fresh ticket.
func (m *module) rpcGetActiveMatch(ctx context.Context, _ runtime.Logger, _ *sql.DB, _ runtime.NakamaModule, _ string) (string, error) {
	uid, _ := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if uid == "" {
		return "", runtime.NewError("user only", 7)
	}
	m.mu.Lock()
	am, ok := m.userMatch[uid]
	m.mu.Unlock()
	if !ok {
		return `{"active":false}`, nil
	}
	loc, ok := m.reg.Locate(am.MatchID)
	if !ok {
		return `{"active":false,"reason":"match_gone"}`, nil
	}
	tk, err := m.ticket(loc, uid, am.Slot, am.Cfg)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]any{"active": true, "match_id": loc.MatchID, "host": loc.Host, "port": loc.Port, "ticket": tk})
	return string(b), nil
}

func (m *module) ticket(loc fleet.Allocation, uid string, slot int, cfg string) (string, error) {
	var n [8]byte
	_, _ = rand.Read(n[:])
	return tickets.Sign(tickets.Payload{V: 1, Kid: 1, MatchID: loc.MatchID, UserID: uid, Slot: slot,
		ServerID: loc.ServerID, Cfg: cfg, Exp: time.Now().Add(tickets.TTL).Unix(),
		Nonce: int64(binary.LittleEndian.Uint64(n[:]) >> 2)}, m.secret)
}

// onMatched allocates an Arena Server and hands each player a ticket. It
// returns "" (no Nakama-hosted match): gameplay happens on the Arena Server.
func (m *module) onMatched(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, entries []runtime.MatchmakerEntry) (string, error) {
	var id [16]byte
	_, _ = rand.Read(id[:])
	matchID := hex.EncodeToString(id[:])
	seed := int64(binary.LittleEndian.Uint64(id[:8]) >> 2)
	// Online play stays Small Arena (mode 1) until online large_timed is
	// scheduled (Phase 6); only the version changed (3).
	cfg := matchcfg.Config{SimVersion: SimVersion, Mode: matchcfg.ModeArenaFFA, Seed: seed, PlayerCount: uint8(len(entries)), GhostCount: 4}
	if err := cfg.Validate(); err != nil {
		logger.Error("invalid match config: %v", err)
		m.notifyAll(ctx, nk, entries, NotifyMatchAborted, map[string]any{"reason": "bad_config"})
		return "", nil
	}
	cfgB64 := base64.StdEncoding.EncodeToString(cfg.Bytes())
	loc, err := m.reg.Allocate(matchID, len(entries), SimVersion, "")
	if err != nil {
		logger.Error("allocation failed: %v", err)
		m.notifyAll(ctx, nk, entries, NotifyMatchAborted, map[string]any{"reason": "no_capacity"})
		return "", nil
	}
	users := make([]string, 0, len(entries))
	notes := make([]*runtime.NotificationSend, 0, len(entries))
	for slot, e := range entries {
		uid := e.GetPresence().GetUserId()
		tk, err := m.ticket(loc, uid, slot, cfgB64)
		if err != nil {
			return "", err
		}
		users = append(users, uid)
		m.mu.Lock()
		m.userMatch[uid] = activeMatch{MatchID: matchID, Slot: slot, Cfg: cfgB64}
		m.mu.Unlock()
		content := map[string]any{"match_id": matchID, "host": loc.Host, "port": loc.Port, "ticket": tk, "slot": slot}
		notes = append(notes, &runtime.NotificationSend{UserID: uid, Subject: "match_ready", Content: content, Code: NotifyMatchReady})
	}
	m.mu.Lock()
	m.matchUsers[matchID] = users
	m.mu.Unlock()
	if err := nk.NotificationsSend(ctx, notes); err != nil {
		logger.Error("notify failed: %v", err)
	}
	logger.Info("match %s allocated on %s (%d players)", matchID, loc.ServerID, len(entries))
	return "", nil
}

func (m *module) notifyAll(ctx context.Context, nk runtime.NakamaModule, entries []runtime.MatchmakerEntry, code int, content map[string]any) {
	notes := make([]*runtime.NotificationSend, 0, len(entries))
	for _, e := range entries {
		notes = append(notes, &runtime.NotificationSend{UserID: e.GetPresence().GetUserId(), Subject: "match_aborted", Content: content, Code: code})
	}
	_ = nk.NotificationsSend(ctx, notes)
}

func (m *module) forget(matchID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	users := m.matchUsers[matchID]
	for _, u := range users {
		if m.userMatch[u].MatchID == matchID {
			delete(m.userMatch, u)
		}
	}
	delete(m.matchUsers, matchID)
	return users
}

// sweeper: crash recovery. A server that misses 3 heartbeats is dead; its
// matches are aborted and players notified (no results, no rating change).
func (m *module) sweeper(logger runtime.Logger, nk runtime.NakamaModule) {
	t := time.NewTicker(2 * time.Second)
	for range t.C {
		for _, ev := range m.reg.Sweep() {
			users := m.forget(ev.MatchID)
			logger.Warn("aborting match %s on %s: %s", ev.MatchID, ev.ServerID, ev.Reason)
			notes := make([]*runtime.NotificationSend, 0, len(users))
			for _, u := range users {
				notes = append(notes, &runtime.NotificationSend{UserID: u, Subject: "match_aborted",
					Content: map[string]any{"match_id": ev.MatchID, "reason": ev.Reason}, Code: NotifyMatchAborted})
			}
			if len(notes) > 0 {
				_ = nk.NotificationsSend(context.Background(), notes)
			}
		}
	}
}
