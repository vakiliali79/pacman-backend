//go:build integration

package integration

// Phase 7: verified runs, progression, account transfer and deletion,
// friends. The verifier is played here by calls with the runtime http_key
// (the real one, headless Godot, is tested from the client repository).

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
)

// fakeReplay: valid outer framing (magic, format, lengths, SHA-256 trailer)
// around random bytes, so every call gives a new replay. The server checks
// only the framing; content is the verifier's job.
func fakeReplay() string {
	body := make([]byte, 64)
	_, _ = rand.Read(body)
	b := []byte("PARP")
	b = binary.LittleEndian.AppendUint16(b, 1)
	b = binary.LittleEndian.AppendUint32(b, 200)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(body)))
	b = append(b, body...)
	sum := sha256.Sum256(b)
	return base64.StdEncoding.EncodeToString(append(b, sum[:]...))
}

func newRunID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// urpc calls a user RPC and decodes the payload into out.
func urpc(t *testing.T, token, id string, payload any, out any) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(payload)
	st, body := call(t, "POST", "/v2/rpc/"+id, token, string(b))
	if st == 200 && out != nil {
		var wrap struct{ Payload string }
		if json.Unmarshal(body, &wrap) != nil || json.Unmarshal([]byte(wrap.Payload), out) != nil {
			t.Fatalf("decode %s", body)
		}
	}
	return st, body
}

// srpc calls a server RPC with the runtime http_key.
func srpc(t *testing.T, id string, payload any, out any) (int, []byte) {
	t.Helper()
	st, body := call(t, "POST", "/v2/rpc/"+id+"?unwrap&http_key="+httpKey, "", payload)
	if st == 200 && out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("decode %s", body)
		}
	}
	return st, body
}

type runStatus struct {
	RunID     string   `json:"run_id"`
	Status    string   `json:"status"`
	Reason    string   `json:"reason"`
	XPAwarded int      `json:"xp_awarded"`
	Unlocked  []string `json:"unlocked"`
}

type claimed struct {
	RunID    string `json:"run_id"`
	Attempt  int    `json:"attempt"`
	Mode     string `json:"mode"`
	BotSkill int    `json:"bot_skill"`
	Replay   string `json:"replay"`
}

type outcome struct {
	Status    string   `json:"status"`
	Reason    string   `json:"reason"`
	XPAwarded int      `json:"xp_awarded"`
	Level     int      `json:"account_level"`
	Unlocked  []string `json:"unlocked"`
}

type progressResp struct {
	AccountLevel int   `json:"account_level"`
	XP           int64 `json:"xp"`
	NextLevelXP  int64 `json:"next_level_xp"`
	XPToday      int   `json:"xp_today"`
	DailyCap     int   `json:"daily_cap"`
	Stats        map[string]struct {
		MatchesPlayed int   `json:"matches_played"`
		Wins          int   `json:"wins"`
		BestScore     int64 `json:"best_score"`
	} `json:"stats"`
	Achievements []struct {
		ID         string  `json:"id"`
		Progress   int     `json:"progress"`
		Target     int     `json:"target"`
		UnlockedAt *string `json:"unlocked_at"`
	} `json:"achievements"`
	PendingRuns int `json:"pending_runs"`
}

func submitRun(t *testing.T, token, mode string) string {
	t.Helper()
	id := newRunID()
	var st runStatus
	code, b := urpc(t, token, "run_submit", map[string]any{"run_id": id, "mode": mode, "sim_version": 4, "bot_skill": -1,
		"claimed_score": 100, "replay": fakeReplay()}, &st)
	mustOK(t, code, b, nil)
	if st.Status != "pending" {
		t.Fatalf("new run status %q", st.Status)
	}
	return id
}

// claimRun claims until it gets runID. Runs of other (earlier) test runs that
// are still queued are rejected on the way.
func claimRun(t *testing.T, runID string) claimed {
	t.Helper()
	for i := 0; i < 500; i++ {
		var r struct{ Run *claimed }
		code, b := srpc(t, "run_claim", map[string]any{}, &r)
		mustOK(t, code, b, nil)
		if r.Run == nil {
			t.Fatalf("run %s never handed out", runID)
		}
		if r.Run.RunID == runID {
			return *r.Run
		}
		srpc(t, "run_verdict", map[string]any{"run_id": r.Run.RunID, "attempt": r.Run.Attempt, "ok": false, "error": "itest_drained", "sim_version": 4}, nil)
	}
	t.Fatal("claim loop")
	return claimed{}
}

func result(mode string, players, rank int, score int64, ticks int64) map[string]any {
	return map[string]any{"mode": mode, "players": players, "rank": rank, "score": score, "items": 50, "deaths": 1,
		"ghosts_eaten": 3, "rivals_eaten": 0, "level_reached": 2, "ticks": ticks, "difficulty": 1}
}

func verdict(t *testing.T, c claimed, res map[string]any) outcome {
	t.Helper()
	var o outcome
	code, b := srpc(t, "run_verdict", map[string]any{"run_id": c.RunID, "attempt": c.Attempt, "ok": true, "error": "", "sim_version": 4, "result": res}, &o)
	mustOK(t, code, b, nil)
	return o
}

func progressOf(t *testing.T, token string) progressResp {
	t.Helper()
	var p progressResp
	code, b := urpc(t, token, "progress_get", map[string]any{}, &p)
	mustOK(t, code, b, nil)
	return p
}

func TestRunVerifiedGivesProgress(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	p := progressOf(t, s.Token)
	if p.XP != 0 || p.AccountLevel != 1 || p.DailyCap != 1500 || len(p.Achievements) != 8 || len(p.Stats) != 3 {
		t.Fatalf("fresh progress %+v", p)
	}
	id := submitRun(t, s.Token, "arena")
	// idempotent: the same run id again returns the stored run
	replay := fakeReplay()
	var again runStatus
	code, b := urpc(t, s.Token, "run_submit", map[string]any{"run_id": id, "mode": "arena", "sim_version": 4, "bot_skill": -1, "claimed_score": 100, "replay": replay}, &again)
	mustOK(t, code, b, nil)
	if again.RunID != id || again.Status != "pending" {
		t.Fatalf("resubmit %+v", again)
	}
	if progressOf(t, s.Token).PendingRuns != 1 {
		t.Fatal("pending count")
	}
	// the verifier calls are server only
	code, b = urpc(t, s.Token, "run_claim", map[string]any{}, nil)
	mustErr(t, code, b, 7, "server only")
	code, b = urpc(t, s.Token, "run_verdict", map[string]any{"run_id": id, "attempt": 1, "ok": true}, nil)
	mustErr(t, code, b, 7, "server only")

	c := claimRun(t, id)
	if c.Mode != "arena" || c.Attempt != 1 || c.Replay == "" {
		t.Fatalf("claim %+v", c)
	}
	o := verdict(t, c, result("arena", 8, 1, 3000, 5400))
	if o.Status != "verified" || o.XPAwarded != 20+40+15 || len(o.Unlocked) != 2 || o.Unlocked[0] != "first_run" || o.Unlocked[1] != "arena_win" {
		t.Fatalf("outcome %+v", o)
	}
	// the same verdict again is stale
	code, b = srpc(t, "run_verdict", map[string]any{"run_id": c.RunID, "attempt": c.Attempt, "ok": true, "error": "", "sim_version": 4, "result": result("arena", 8, 1, 3000, 5400)}, nil)
	mustErr(t, code, b, 9, "stale")

	var sts struct{ Runs []runStatus }
	code, b = urpc(t, s.Token, "run_status", map[string]any{"run_ids": []string{id, newRunID()}}, &sts)
	mustOK(t, code, b, nil)
	if len(sts.Runs) != 2 || sts.Runs[0].Status != "verified" || sts.Runs[0].XPAwarded != 75 || len(sts.Runs[0].Unlocked) != 2 || sts.Runs[1].Status != "unknown" {
		t.Fatalf("statuses %+v", sts.Runs)
	}
	p = progressOf(t, s.Token)
	if p.XP != 75 || p.XPToday != 75 || p.Stats["arena"].MatchesPlayed != 1 || p.Stats["arena"].Wins != 1 || p.Stats["arena"].BestScore != 3000 || p.PendingRuns != 0 {
		t.Fatalf("progress after run %+v", p)
	}
	// XP is visible in the Phase 5 profile too, and still not writable there
	_, _, prof := rpc(t, s.Token, "profile_get", map[string]any{})
	if prof.XP != 75 || prof.AccountLevel != 1 {
		t.Fatalf("profile xp %d level %d", prof.XP, prof.AccountLevel)
	}
	code, b = urpc(t, s.Token, "profile_update", map[string]any{"xp": 99999}, nil)
	mustErr(t, code, b, 3, "")
	// another user cannot see this run
	other := deviceAuth(t, randomDevice())
	code, b = urpc(t, other.Token, "run_status", map[string]any{"run_ids": []string{id}}, &sts)
	mustOK(t, code, b, nil)
	if sts.Runs[0].Status != "unknown" {
		t.Fatalf("another account sees the run: %+v", sts.Runs[0])
	}
	// nor take its id
	code, b = urpc(t, other.Token, "run_submit", map[string]any{"run_id": id, "mode": "arena", "sim_version": 4, "bot_skill": -1, "claimed_score": 1, "replay": fakeReplay()}, nil)
	mustErr(t, code, b, 6, "another account")
}

func TestDuplicateReplayRefused(t *testing.T) {
	a := deviceAuth(t, randomDevice())
	b := deviceAuth(t, randomDevice())
	replay := fakeReplay()
	code, body := urpc(t, a.Token, "run_submit", map[string]any{"run_id": newRunID(), "mode": "classic", "sim_version": 4, "bot_skill": -1, "claimed_score": 1, "replay": replay}, nil)
	mustOK(t, code, body, nil)
	for _, tok := range []string{a.Token, b.Token} {
		code, body = urpc(t, tok, "run_submit", map[string]any{"run_id": newRunID(), "mode": "classic", "sim_version": 4, "bot_skill": -1, "claimed_score": 1, "replay": replay}, nil)
		mustErr(t, code, body, 6, "duplicate_replay")
	}
}

func TestRunRejections(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	id := submitRun(t, s.Token, "arena")
	c := claimRun(t, id)
	var o outcome
	code, b := srpc(t, "run_verdict", map[string]any{"run_id": c.RunID, "attempt": c.Attempt, "ok": false, "error": "bot_mismatch", "sim_version": 4}, &o)
	mustOK(t, code, b, nil)
	if o.Status != "rejected" || o.Reason != "bot_mismatch" {
		t.Fatalf("rejection %+v", o)
	}
	// a verified result for another mode than submitted is refused
	id = submitRun(t, s.Token, "arena")
	o = verdict(t, claimRun(t, id), result("classic", 1, 1, 50000, 5000))
	if o.Status != "rejected" || o.Reason != "mode_mismatch" {
		t.Fatalf("mode mismatch %+v", o)
	}
	// shorter than 30 s: verified, but nothing counts
	id = submitRun(t, s.Token, "large_arena")
	o = verdict(t, claimRun(t, id), result("large_arena", 8, 1, 9000, 899))
	if o.Status != "verified" || o.XPAwarded != 0 || o.Reason != "too_short" {
		t.Fatalf("short run %+v", o)
	}
	p := progressOf(t, s.Token)
	if p.XP != 0 || p.Stats["large_arena"].MatchesPlayed != 0 || p.Stats["arena"].MatchesPlayed != 0 {
		t.Fatalf("rejected or short runs counted: %+v", p)
	}
	// impossible values in a verdict are refused outright
	id = submitRun(t, s.Token, "arena")
	c = claimRun(t, id)
	code, b = srpc(t, "run_verdict", map[string]any{"run_id": c.RunID, "attempt": c.Attempt, "ok": true, "error": "", "sim_version": 4, "result": result("arena", 8, 9, 1, 5400)}, nil)
	mustErr(t, code, b, 3, "")
	verdict(t, c, result("arena", 8, 8, 0, 5400))
}

func TestDailyCapAndLevels(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	total := 0
	for i := 0; i < 6; i++ { // 6 x 270 XP > 1500
		o := verdict(t, claimRun(t, submitRun(t, s.Token, "classic")), map[string]any{"mode": "classic", "players": 1, "rank": 1,
			"score": 1_000_000, "items": 300, "deaths": 3, "ghosts_eaten": 20, "rivals_eaten": 0, "level_reached": 12, "ticks": 20000, "difficulty": 1})
		total += o.XPAwarded
	}
	p := progressOf(t, s.Token)
	if total != 1500 || p.XP != 1500 || p.XPToday != 1500 || p.AccountLevel != 6 || p.NextLevelXP != 2100 {
		t.Fatalf("cap: awarded %d, progress %+v", total, p)
	}
	unlocked := map[string]bool{}
	for _, a := range p.Achievements {
		if a.UnlockedAt != nil {
			unlocked[a.ID] = true
		}
		if a.ID == "ghosts_100" && a.Progress != 100 {
			t.Fatalf("ghosts_100 progress %d (120 eaten, capped at 100)", a.Progress)
		}
	}
	for _, id := range []string{"first_run", "classic_10k", "classic_level_5", "ghosts_100"} {
		if !unlocked[id] {
			t.Fatalf("%s not unlocked: %+v", id, p.Achievements)
		}
	}
	if p.Stats["classic"].MatchesPlayed != 6 {
		t.Fatal("capped runs still count in stats")
	}
}

func TestRunSubmitLimits(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	good := map[string]any{"run_id": newRunID(), "mode": "classic", "sim_version": 4, "bot_skill": -1, "claimed_score": 1, "replay": fakeReplay()}
	for name, mutate := range map[string]func(m map[string]any){
		"unknown field": func(m map[string]any) { m["xp"] = 10 },
		"bad run id":    func(m map[string]any) { m["run_id"] = "abc" },
		"bad mode":      func(m map[string]any) { m["mode"] = "daily" },
		"bad replay":    func(m map[string]any) { m["replay"] = base64.StdEncoding.EncodeToString([]byte("PARPxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx")) },
	} {
		m := map[string]any{}
		for k, v := range good {
			m[k] = v
		}
		mutate(m)
		code, b := urpc(t, s.Token, "run_submit", m, nil)
		mustErr(t, code, b, 3, "")
		_ = name
	}
	for i := 0; i < 30; i++ {
		submitRun(t, s.Token, "classic")
	}
	code, b := urpc(t, s.Token, "run_submit", good, nil)
	mustErr(t, code, b, 8, "rate_limited")
	// drain this account's queue so later tests do not trip over it
	for {
		var r struct{ Run *claimed }
		srpc(t, "run_claim", map[string]any{}, &r)
		if r.Run == nil {
			break
		}
		srpc(t, "run_verdict", map[string]any{"run_id": r.Run.RunID, "attempt": r.Run.Attempt, "ok": false, "error": "itest_drained", "sim_version": 4}, nil)
	}
}

func accountID(t *testing.T, token string) string {
	t.Helper()
	var acc struct{ User struct{ ID, Username string } }
	st, b := call(t, "GET", "/v2/account", token, nil)
	mustOK(t, st, b, &acc)
	return acc.User.ID
}

func TestAccountTransfer(t *testing.T) {
	oldDevice, newDevice := randomDevice(), randomDevice()
	a := deviceAuth(t, oldDevice)
	aid := accountID(t, a.Token)
	verdict(t, claimRun(t, submitRun(t, a.Token, "arena")), result("arena", 8, 2, 2000, 5400))
	before := progressOf(t, a.Token)

	var tc struct {
		Code string `json:"code"`
		TTL  int    `json:"ttl_s"`
	}
	code, b := urpc(t, a.Token, "account_transfer_create", map[string]any{}, &tc)
	mustOK(t, code, b, nil)
	if len(tc.Code) != 11 || tc.TTL != 600 {
		t.Fatalf("code %+v", tc)
	}
	// a second code replaces the first
	first := tc.Code
	code, b = urpc(t, a.Token, "account_transfer_create", map[string]any{}, &tc)
	mustOK(t, code, b, nil)

	n := deviceAuth(t, newDevice)
	if accountID(t, n.Token) == aid {
		t.Fatal("new device already on the account")
	}
	code, b = urpc(t, n.Token, "account_transfer_claim", map[string]any{"code": first}, nil)
	mustErr(t, code, b, 9, "invalid_code")
	code, b = urpc(t, n.Token, "account_transfer_claim", map[string]any{"code": "not a code"}, nil)
	mustErr(t, code, b, 9, "invalid_code")
	// an account with progress cannot be given up for a code
	code, b = urpc(t, a.Token, "account_transfer_claim", map[string]any{"code": tc.Code}, nil)
	mustErr(t, code, b, 9, "account_not_empty")
	var claim struct {
		OK     bool   `json:"ok"`
		UserID string `json:"user_id"`
	}
	code, b = urpc(t, n.Token, "account_transfer_claim", map[string]any{"code": tc.Code}, &claim)
	mustOK(t, code, b, nil)
	if !claim.OK || claim.UserID != aid {
		t.Fatalf("claim %+v", claim)
	}
	// the new device now signs in to the old account, with its progress
	n2 := deviceAuth(t, newDevice)
	if n2.Created || accountID(t, n2.Token) != aid {
		t.Fatalf("new device not on the account (created %v)", n2.Created)
	}
	after := progressOf(t, n2.Token)
	if after.XP != before.XP || after.XP == 0 || after.Stats["arena"].MatchesPlayed != 1 {
		t.Fatalf("progress did not follow: before %+v after %+v", before, after)
	}
	// and the old device still does
	if accountID(t, deviceAuth(t, oldDevice).Token) != aid {
		t.Fatal("old device lost the account")
	}
	// the code works once
	other := deviceAuth(t, randomDevice())
	code, b = urpc(t, other.Token, "account_transfer_claim", map[string]any{"code": tc.Code}, nil)
	mustErr(t, code, b, 9, "invalid_code")
	// a code of one's own (empty) account
	e := deviceAuth(t, randomDevice())
	code, b = urpc(t, e.Token, "account_transfer_create", map[string]any{}, &tc)
	mustOK(t, code, b, nil)
	code, b = urpc(t, e.Token, "account_transfer_claim", map[string]any{"code": tc.Code}, nil)
	mustErr(t, code, b, 9, "same_account")
}

func TestTransferClaimRateLimit(t *testing.T) {
	s := deviceAuth(t, randomDevice())
	for i := 0; i < 10; i++ {
		code, b := urpc(t, s.Token, "account_transfer_claim", map[string]any{"code": "AAAAA-AAAAA"}, nil)
		mustErr(t, code, b, 9, "invalid_code")
	}
	code, b := urpc(t, s.Token, "account_transfer_claim", map[string]any{"code": "AAAAA-AAAAA"}, nil)
	mustErr(t, code, b, 8, "rate_limited")
}

func TestAccountDelete(t *testing.T) {
	dev := randomDevice()
	s := deviceAuth(t, dev)
	verdict(t, claimRun(t, submitRun(t, s.Token, "classic")), result("classic", 1, 1, 5000, 3000))
	code, b := urpc(t, s.Token, "account_delete", map[string]any{}, nil)
	mustErr(t, code, b, 3, "DELETE")
	code, b = urpc(t, s.Token, "account_delete", map[string]any{"confirm": "DELETE"}, nil)
	mustOK(t, code, b, nil)
	again := deviceAuth(t, dev)
	if !again.Created {
		t.Fatal("deleted account still signs in")
	}
	p := progressOf(t, again.Token)
	if p.XP != 0 || p.Stats["classic"].MatchesPlayed != 0 {
		t.Fatalf("progress survived deletion: %+v", p)
	}
}

type friend struct {
	UserID       string `json:"user_id"`
	Username     string `json:"username"`
	State        int    `json:"state"`
	AccountLevel int    `json:"account_level"`
}

func friendsOf(t *testing.T, token string) map[string]friend {
	t.Helper()
	var r struct {
		Friends []friend
		Max     int
	}
	code, b := urpc(t, token, "friend_list", map[string]any{}, &r)
	mustOK(t, code, b, nil)
	if r.Max != 100 {
		t.Fatalf("max %d", r.Max)
	}
	out := map[string]friend{}
	for _, f := range r.Friends {
		out[f.UserID] = f
	}
	return out
}

func usernameOf(t *testing.T, token string) string {
	var acc struct{ User struct{ ID, Username string } }
	st, b := call(t, "GET", "/v2/account", token, nil)
	mustOK(t, st, b, &acc)
	return acc.User.Username
}

func TestFriends(t *testing.T) {
	a, b, c := deviceAuth(t, randomDevice()), deviceAuth(t, randomDevice()), deviceAuth(t, randomDevice())
	aid, bid, cid := accountID(t, a.Token), accountID(t, b.Token), accountID(t, c.Token)
	verdict(t, claimRun(t, submitRun(t, b.Token, "arena")), result("arena", 8, 1, 4000, 5400))

	code, body := urpc(t, a.Token, "friend_add", map[string]any{"username": usernameOf(t, b.Token)}, nil)
	mustOK(t, code, body, nil)
	if f := friendsOf(t, a.Token)[bid]; f.State != 1 || f.AccountLevel != 0 {
		t.Fatalf("invite sent: %+v", f)
	}
	if f := friendsOf(t, b.Token)[aid]; f.State != 2 {
		t.Fatalf("invite received: %+v", f)
	}
	// not mutual yet: no profile
	code, body = urpc(t, a.Token, "friend_profile", map[string]any{"user_id": bid}, nil)
	mustErr(t, code, body, 5, "not_found")
	// B accepts
	code, body = urpc(t, b.Token, "friend_add", map[string]any{"username": usernameOf(t, a.Token)}, nil)
	mustOK(t, code, body, nil)
	if f := friendsOf(t, a.Token)[bid]; f.State != 0 || f.AccountLevel != 1 {
		t.Fatalf("mutual: %+v", f)
	}
	var prof struct {
		AccountLevel int `json:"account_level"`
		Stats        map[string]struct {
			MatchesPlayed int `json:"matches_played"`
			Wins          int `json:"wins"`
		}
	}
	code, body = urpc(t, a.Token, "friend_profile", map[string]any{"user_id": bid}, &prof)
	mustOK(t, code, body, nil)
	if prof.Stats["arena"].Wins != 1 {
		t.Fatalf("friend profile %+v", prof)
	}
	// a stranger's profile is not visible
	code, body = urpc(t, c.Token, "friend_profile", map[string]any{"user_id": bid}, nil)
	mustErr(t, code, body, 5, "not_found")
	// bad and impossible requests
	code, body = urpc(t, a.Token, "friend_add", map[string]any{"username": "no-such-user-" + newRunID()}, nil)
	mustErr(t, code, body, 5, "not_found")
	code, body = urpc(t, a.Token, "friend_add", map[string]any{"username": usernameOf(t, a.Token)}, nil)
	mustErr(t, code, body, 3, "same_account")
	code, body = urpc(t, a.Token, "friend_remove", map[string]any{"user_id": "x"}, nil)
	mustErr(t, code, body, 3, "")
	// remove
	code, body = urpc(t, a.Token, "friend_remove", map[string]any{"user_id": bid}, nil)
	mustOK(t, code, body, nil)
	if _, ok := friendsOf(t, a.Token)[bid]; ok {
		t.Fatal("removed friend still listed")
	}
	if _, ok := friendsOf(t, b.Token)[aid]; ok {
		t.Fatal("removal not mutual")
	}
	// block: C blocks A; A cannot then add C
	code, body = urpc(t, c.Token, "friend_block", map[string]any{"user_id": aid}, nil)
	mustOK(t, code, body, nil)
	if f := friendsOf(t, c.Token)[aid]; f.State != 3 {
		t.Fatalf("blocked state %+v", f)
	}
	urpc(t, a.Token, "friend_add", map[string]any{"username": usernameOf(t, c.Token)}, nil)
	if f, ok := friendsOf(t, c.Token)[aid]; !ok || f.State != 3 {
		t.Fatalf("a blocked user's invite changed the block: %+v", f)
	}
	code, body = urpc(t, a.Token, "friend_profile", map[string]any{"user_id": cid}, nil)
	mustErr(t, code, body, 5, "not_found")
}

func TestPhase7RPCsNeedUser(t *testing.T) {
	for _, id := range []string{"run_submit", "run_status", "progress_get", "account_transfer_create", "account_transfer_claim",
		"account_delete", "friend_list", "friend_add", "friend_remove", "friend_block", "friend_profile"} {
		code, b := srpc(t, id, map[string]any{}, nil)
		mustErr(t, code, b, 7, "user only")
	}
	_ = fmt.Sprint
}
