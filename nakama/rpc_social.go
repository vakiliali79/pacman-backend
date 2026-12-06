package main

// Phase 7 friends RPCs over Nakama's friend system, user session only
// (pacman-client docs/phase7-plan.md, D3):
//   friend_list     {} -> {friends: [{user_id, username, display_name, state, account_level?}], max}
//   friend_add      {username} -> {ok}    send an invite, or accept one
//   friend_remove   {user_id} -> {ok}     remove, decline or cancel
//   friend_block    {user_id} -> {ok}
//   friend_profile  {user_id} -> {user_id, username, display_name, account_level, stats}
// States: 0 friends, 1 invite sent, 2 invite received, 3 blocked.
// Level and stats are shown for mutual friends (state 0) only.

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"time"

	"github.com/heroiclabs/nakama-common/api"
	"github.com/heroiclabs/nakama-common/runtime"
	"github.com/vakiliali79/pacman-backend/nakama/internal/progression"
	"github.com/vakiliali79/pacman-backend/nakama/internal/runs"
)

const (
	MaxFriends     = 100 // friends + open invites per account
	friendMutual   = 0
	friendBlocked  = 3
	friendListPage = 1000
)

// Nakama usernames: 1-128 characters, no spaces or control characters.
var usernameRe = regexp.MustCompile(`^[^\s\x00-\x1f]{1,128}$`)

type friendRow struct {
	UserID       string `json:"user_id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	State        int    `json:"state"`
	AccountLevel int    `json:"account_level,omitempty"`
}

func allFriends(ctx context.Context, nk runtime.NakamaModule, uid string) ([]*api.Friend, error) {
	var out []*api.Friend
	cursor := ""
	for {
		page, next, err := nk.FriendsList(ctx, uid, friendListPage, nil, cursor)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if next == "" || len(page) == 0 {
			return out, nil
		}
		cursor = next
	}
}

func levelsOf(ctx context.Context, db *sql.DB, ids []string) (map[string]int, error) {
	out := map[string]int{}
	if len(ids) == 0 {
		return out, nil
	}
	b, _ := json.Marshal(ids)
	rows, err := db.QueryContext(ctx, `SELECT user_id::text, xp FROM arena.player_profile
		WHERE user_id IN (SELECT jsonb_array_elements_text($1::jsonb)::uuid)`, string(b))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var xp int64
		if err := rows.Scan(&id, &xp); err != nil {
			return nil, err
		}
		out[id] = progression.LevelForXP(xp)
	}
	return out, rows.Err()
}

func socialInternal(logger runtime.Logger, what string, err error) error {
	logger.Error("arena: %s: %v", what, err)
	return runtime.NewError("unavailable", codeInternal)
}

func rpcFriendList(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, _ string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	fs, err := allFriends(ctx, nk, uid)
	if err != nil {
		return "", socialInternal(logger, "friend_list", err)
	}
	var mutual []string
	for _, f := range fs {
		if f.GetState().GetValue() == friendMutual {
			mutual = append(mutual, f.GetUser().GetId())
		}
	}
	levels, err := levelsOf(ctx, db, mutual)
	if err != nil {
		return "", socialInternal(logger, "friend levels", err)
	}
	rows := make([]friendRow, 0, len(fs))
	for _, f := range fs {
		r := friendRow{UserID: f.GetUser().GetId(), Username: f.GetUser().GetUsername(), DisplayName: f.GetUser().GetDisplayName(),
			State: int(f.GetState().GetValue())}
		if r.State == friendMutual {
			r.AccountLevel = max(levels[r.UserID], 1)
		}
		rows = append(rows, r)
	}
	return jsonOut(map[string]any{"friends": rows, "max": MaxFriends})
}

func rpcFriendAdd(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, err := userOnly(ctx)
	if err != nil {
		return "", err
	}
	var p struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil || !usernameRe.MatchString(p.Username) {
		return "", runtime.NewError("bad payload", codeInvalidArgument)
	}
	users, err := nk.UsersGetUsername(ctx, []string{p.Username})
	if err != nil {
		return "", socialInternal(logger, "friend_add lookup", err)
	}
	if len(users) == 0 {
		return "", runtime.NewError("not_found", codeNotFound)
	}
	target := users[0].GetId()
	if target == uid {
		return "", runtime.NewError("same_account", codeInvalidArgument)
	}
	fs, err := allFriends(ctx, nk, uid)
	if err != nil {
		return "", socialInternal(logger, "friend_add list", err)
	}
	open := 0
	for _, f := range fs {
		if f.GetUser().GetId() == target {
			if f.GetState().GetValue() == friendBlocked {
				return "", runtime.NewError("blocked", codeFailedPrecondition)
			}
			open = -1 << 30 // already listed: accepting or re-sending never grows the list
		}
		if f.GetState().GetValue() != friendBlocked {
			open++
		}
	}
	if open >= MaxFriends {
		return "", runtime.NewError("too_many_friends", codeResourceExhausted)
	}
	username, _ := ctx.Value(runtime.RUNTIME_CTX_USERNAME).(string)
	if err := nk.FriendsAdd(ctx, uid, username, []string{target}, nil, nil); err != nil {
		return "", socialInternal(logger, "friend_add", err)
	}
	return `{"ok":true}`, nil
}

func friendTarget(ctx context.Context, payload string) (uid, target string, err error) {
	if uid, err = userOnly(ctx); err != nil {
		return "", "", err
	}
	var p struct {
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil || !runs.IsUUID(p.UserID) || p.UserID == uid {
		return "", "", runtime.NewError("bad payload", codeInvalidArgument)
	}
	return uid, p.UserID, nil
}

func rpcFriendRemove(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, target, err := friendTarget(ctx, payload)
	if err != nil {
		return "", err
	}
	username, _ := ctx.Value(runtime.RUNTIME_CTX_USERNAME).(string)
	if err := nk.FriendsDelete(ctx, uid, username, []string{target}, nil); err != nil {
		return "", socialInternal(logger, "friend_remove", err)
	}
	return `{"ok":true}`, nil
}

func rpcFriendBlock(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, target, err := friendTarget(ctx, payload)
	if err != nil {
		return "", err
	}
	username, _ := ctx.Value(runtime.RUNTIME_CTX_USERNAME).(string)
	if err := nk.FriendsBlock(ctx, uid, username, []string{target}, nil); err != nil {
		return "", socialInternal(logger, "friend_block", err)
	}
	return `{"ok":true}`, nil
}

func rpcFriendProfile(ctx context.Context, logger runtime.Logger, db *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	uid, target, err := friendTarget(ctx, payload)
	if err != nil {
		return "", err
	}
	fs, err := allFriends(ctx, nk, uid)
	if err != nil {
		return "", socialInternal(logger, "friend_profile list", err)
	}
	var friend *api.Friend
	for _, f := range fs {
		if f.GetUser().GetId() == target && f.GetState().GetValue() == friendMutual {
			friend = f
		}
	}
	if friend == nil {
		// Not a mutual friend: the same answer as an unknown user.
		return "", runtime.NewError("not_found", codeNotFound)
	}
	p, err := runs.GetProgress(ctx, db, target, time.Now())
	if err != nil {
		return "", socialInternal(logger, "friend_profile progress", err)
	}
	unlocked := 0
	for _, a := range p.Achievements {
		if a.UnlockedAt != nil {
			unlocked++
		}
	}
	return jsonOut(map[string]any{"user_id": target, "username": friend.GetUser().GetUsername(),
		"display_name": friend.GetUser().GetDisplayName(), "account_level": p.AccountLevel, "stats": p.Stats,
		"achievements_unlocked": unlocked, "achievements_total": len(p.Achievements)})
}
