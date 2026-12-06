// Package runs is the Phase 7 run pipeline (docs/04-database-schema.md §5,
// pacman-client docs/phase7-plan.md): a client submits the replay of a game
// it played offline; a verifier (headless Godot, server key) claims it,
// re-simulates it and reports a verdict; only a verified verdict writes XP,
// stats and achievements, in one transaction.
package runs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/vakiliali79/pacman-backend/nakama/internal/progression"
)

const (
	MaxReplayBytes   = 262144 // arena.replay size limit
	MaxRequestBytes  = MaxReplayBytes*4/3 + 1024
	MaxPerHour       = 30  // submissions per user per hour
	MaxPending       = 100 // runs waiting for a verdict per user
	MaxStatusIDs     = 50
	StaleClaim       = 5 * time.Minute // a claim older than this is handed out again
	MaxAttempts      = 3               // then the run is rejected as verifier_failed
	ReplayRetention  = 30 * 24 * time.Hour
	replayFormat     = 1
	replayHeaderSize = 4 + 2 + 4 + 4
)

var (
	ErrPayload     = errors.New("bad payload")
	ErrRunID       = errors.New("run_id must be a UUID")
	ErrReplay      = errors.New("replay is not a valid replay file")
	ErrTooLarge    = fmt.Errorf("replay larger than %d bytes", MaxReplayBytes)
	ErrMode        = errors.New("unknown mode")
	ErrRunIDTaken  = errors.New("run_id belongs to another account")
	ErrDuplicate   = errors.New("duplicate_replay")
	ErrRateLimited = errors.New("rate_limited")
	ErrStale       = errors.New("stale verdict")
	ErrNoRun       = errors.New("run not found")
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsUUID: lower-case canonical UUID text.
func IsUUID(s string) bool { return uuidRe.MatchString(s) }

// Submit is the run_submit payload.
type Submit struct {
	RunID        string `json:"run_id"`
	Mode         string `json:"mode"`
	SimVersion   int    `json:"sim_version"`
	BotSkill     int    `json:"bot_skill"`
	ClaimedScore int64  `json:"claimed_score"`
	Replay       string `json:"replay"` // base64
	replay       []byte
}

// Bytes is the decoded replay (after ParseSubmit).
func (s *Submit) Bytes() []byte { return s.replay }

// ParseSubmit validates a run_submit payload. Only the replay's outer
// framing is checked here (magic, format, lengths, SHA-256 trailer); the
// verifier checks everything else by re-simulation.
func ParseSubmit(payload string) (*Submit, error) {
	if len(payload) > MaxRequestBytes {
		return nil, ErrTooLarge
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.DisallowUnknownFields()
	var s Submit
	if err := dec.Decode(&s); err != nil {
		return nil, ErrPayload
	}
	if !IsUUID(s.RunID) {
		return nil, ErrRunID
	}
	if s.Mode != progression.ModeClassic && s.Mode != progression.ModeArena && s.Mode != progression.ModeLargeArena {
		return nil, ErrMode
	}
	if s.SimVersion < 1 || s.SimVersion > 1000 || s.BotSkill < -1 || s.BotSkill > 7 || s.ClaimedScore < 0 {
		return nil, ErrPayload
	}
	b, err := base64.StdEncoding.DecodeString(s.Replay)
	if err != nil {
		return nil, ErrReplay
	}
	if len(b) > MaxReplayBytes {
		return nil, ErrTooLarge
	}
	if err := CheckFraming(b); err != nil {
		return nil, err
	}
	s.replay = b
	return &s, nil
}

// CheckFraming checks the replay file layout (client src/core/io/replay.gd):
// "PARP" | u16 format | u32 body_len | u32 zstd_len | zstd | sha256(previous).
func CheckFraming(b []byte) error {
	if len(b) < replayHeaderSize+sha256.Size+1 || !bytes.Equal(b[:4], []byte("PARP")) {
		return ErrReplay
	}
	if binary.LittleEndian.Uint16(b[4:6]) != replayFormat {
		return ErrReplay
	}
	zlen := int(binary.LittleEndian.Uint32(b[10:14]))
	if zlen < 1 || replayHeaderSize+zlen+sha256.Size != len(b) {
		return ErrReplay
	}
	sum := sha256.Sum256(b[:len(b)-sha256.Size])
	if !bytes.Equal(sum[:], b[len(b)-sha256.Size:]) {
		return ErrReplay
	}
	return nil
}

// Status is one run as run_status returns it.
type Status struct {
	RunID      string   `json:"run_id"`
	Status     string   `json:"status"`
	Reason     string   `json:"reason,omitempty"`
	XPAwarded  int      `json:"xp_awarded"`
	Unlocked   []string `json:"unlocked,omitempty"`
	Score      *int64   `json:"verified_score,omitempty"`
	ModeResult string   `json:"mode"`
}

func newUUID(ctx context.Context, tx *sql.Tx) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT gen_random_uuid()::text`).Scan(&id)
	return id, err
}

// SubmitRun stores a submitted run as pending. A repeated run_id of the same
// user returns the stored status (idempotent); a replay already stored under
// any account is refused with ErrDuplicate.
func SubmitRun(ctx context.Context, db *sql.DB, uid string, s *Submit) (*Status, error) {
	if st, err := statusOf(ctx, db, uid, s.RunID); err == nil {
		return st, nil
	} else if !errors.Is(err, ErrNoRun) {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Serialise one user's submissions so the limits below hold.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('arena_run_submit:' || $1))`, uid); err != nil {
		return nil, err
	}
	var owner string
	switch err := tx.QueryRowContext(ctx, `SELECT user_id::text FROM arena.single_player_run WHERE id = $1`, s.RunID).Scan(&owner); {
	case err == nil:
		if owner != uid {
			return nil, ErrRunIDTaken
		}
		tx.Rollback()
		return statusOf(ctx, db, uid, s.RunID)
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	var lastHour, pending int
	if err := tx.QueryRowContext(ctx, `SELECT
			count(*) FILTER (WHERE submitted_at > now() - interval '1 hour'),
			count(*) FILTER (WHERE status IN ('pending', 'verifying'))
		FROM arena.single_player_run WHERE user_id = $1`, uid).Scan(&lastHour, &pending); err != nil {
		return nil, err
	}
	if lastHour >= MaxPerHour || pending >= MaxPending {
		return nil, ErrRateLimited
	}
	sum := sha256.Sum256(s.replay)
	rid, err := newUUID(ctx, tx)
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO arena.replay (id, kind, sim_version, gen_version, size_bytes, sha256, data, expires_at)
		VALUES ($1, 'single_player', $2, 0, $3, $4, $5, now() + $6::interval) ON CONFLICT (sha256) DO NOTHING`,
		rid, s.SimVersion, len(s.replay), sum[:], s.replay, fmt.Sprintf("%d seconds", int(ReplayRetention.Seconds())))
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrDuplicate
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO arena.single_player_run (id, user_id, mode, bot_skill, claimed_score, replay_id, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'pending')`, s.RunID, uid, s.Mode, s.BotSkill, s.ClaimedScore, rid); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Status{RunID: s.RunID, Status: "pending", ModeResult: s.Mode}, nil
}

type querier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func statusOf(ctx context.Context, q querier, uid, runID string) (*Status, error) {
	var st Status
	var reason sql.NullString
	var score sql.NullInt64
	var result []byte
	err := q.QueryRowContext(ctx, `SELECT id::text, status, reject_reason, xp_awarded, verified_score, mode, coalesce(result, '{}'::jsonb)
		FROM arena.single_player_run WHERE id = $1 AND user_id = $2`, runID, uid).
		Scan(&st.RunID, &st.Status, &reason, &st.XPAwarded, &score, &st.ModeResult, &result)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoRun
	}
	if err != nil {
		return nil, err
	}
	st.Reason = reason.String
	if score.Valid {
		st.Score = &score.Int64
	}
	var r struct {
		Unlocked []string `json:"unlocked"`
	}
	_ = json.Unmarshal(result, &r)
	st.Unlocked = r.Unlocked
	// the verifier's own reasons for a pending retry are internal
	if st.Status == "verifying" {
		st.Status = "pending"
	}
	return &st, nil
}

// Statuses returns the user's runs among ids; unknown ids are "unknown".
func Statuses(ctx context.Context, db *sql.DB, uid string, ids []string) ([]Status, error) {
	if len(ids) > MaxStatusIDs {
		return nil, ErrPayload
	}
	out := make([]Status, 0, len(ids))
	for _, id := range ids {
		if !IsUUID(id) {
			return nil, ErrRunID
		}
		st, err := statusOf(ctx, db, uid, id)
		if errors.Is(err, ErrNoRun) {
			out = append(out, Status{RunID: id, Status: "unknown"})
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, *st)
	}
	return out, nil
}

// Claimed is one run handed to a verifier.
type Claimed struct {
	RunID    string `json:"run_id"`
	Attempt  int    `json:"attempt"`
	Mode     string `json:"mode"`
	BotSkill int    `json:"bot_skill"`
	Replay   string `json:"replay"` // base64
}

// Claim hands the oldest pending run (or one whose claim went stale) to a
// verifier. Runs that failed MaxAttempts times are rejected. nil: no work.
func Claim(ctx context.Context, db *sql.DB) (*Claimed, error) {
	for {
		var c Claimed
		var data []byte
		err := db.QueryRowContext(ctx, `UPDATE arena.single_player_run r SET status = 'verifying', attempts = r.attempts + 1, claimed_at = now()
			WHERE r.id = (SELECT id FROM arena.single_player_run
				WHERE status = 'pending' OR (status = 'verifying' AND claimed_at < now() - $1::interval)
				ORDER BY submitted_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING r.id::text, r.attempts, r.mode, r.bot_skill, (SELECT data FROM arena.replay WHERE id = r.replay_id)`,
			fmt.Sprintf("%d seconds", int(StaleClaim.Seconds()))).Scan(&c.RunID, &c.Attempt, &c.Mode, &c.BotSkill, &data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if c.Attempt > MaxAttempts {
			if _, err := db.ExecContext(ctx, `UPDATE arena.single_player_run SET status = 'rejected', reject_reason = 'verifier_failed', verified_at = now()
				WHERE id = $1 AND status = 'verifying'`, c.RunID); err != nil {
				return nil, err
			}
			continue
		}
		c.Replay = base64.StdEncoding.EncodeToString(data)
		return &c, nil
	}
}

// Verdict is the run_verdict payload from the verifier.
type Verdict struct {
	RunID      string              `json:"run_id"`
	Attempt    int                 `json:"attempt"`
	OK         bool                `json:"ok"`
	Error      string              `json:"error"`
	SimVersion int                 `json:"sim_version"`
	Result     *progression.Result `json:"result"`
}

// ParseVerdict validates a run_verdict payload.
func ParseVerdict(payload string) (*Verdict, error) {
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.DisallowUnknownFields()
	var v Verdict
	if err := dec.Decode(&v); err != nil || !IsUUID(v.RunID) || v.Attempt < 1 {
		return nil, ErrPayload
	}
	if v.OK {
		if v.Result == nil || v.Result.Validate() != nil {
			return nil, ErrPayload
		}
	} else if v.Error == "" || len(v.Error) > 64 {
		return nil, ErrPayload
	}
	return &v, nil
}

// Outcome is what applying a verdict did.
type Outcome struct {
	Status    string   `json:"status"`
	Reason    string   `json:"reason,omitempty"`
	XPAwarded int      `json:"xp_awarded"`
	Level     int      `json:"account_level"`
	Unlocked  []string `json:"unlocked"`
}

var modes = []string{progression.ModeClassic, progression.ModeArena, progression.ModeLargeArena}

// ApplyVerdict writes a verdict in one transaction: the run, and for a
// verified run that counts, XP (daily cap), level, the mode's stats and the
// achievements. The run must be claimed by the same attempt.
func ApplyVerdict(ctx context.Context, db *sql.DB, v *Verdict, now time.Time) (*Outcome, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var uid, mode, status string
	var attempts int
	err = tx.QueryRowContext(ctx, `SELECT user_id::text, mode, status, attempts FROM arena.single_player_run WHERE id = $1 FOR UPDATE`, v.RunID).
		Scan(&uid, &mode, &status, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoRun
	}
	if err != nil {
		return nil, err
	}
	if status != "verifying" || attempts != v.Attempt {
		return nil, ErrStale
	}
	reject := func(reason string) (*Outcome, error) {
		if _, err := tx.ExecContext(ctx, `UPDATE arena.single_player_run SET status = 'rejected', reject_reason = $2, verified_at = now() WHERE id = $1`, v.RunID, reason); err != nil {
			return nil, err
		}
		details, _ := json.Marshal(map[string]any{"run_id": v.RunID, "reason": reason})
		if _, err := tx.ExecContext(ctx, `INSERT INTO arena.audit_event (user_id, kind, severity, details) VALUES ($1, 'run_rejected', 2, $2)`, uid, details); err != nil {
			return nil, err
		}
		return &Outcome{Status: "rejected", Reason: reason, Unlocked: []string{}}, tx.Commit()
	}
	if !v.OK {
		return reject(v.Error)
	}
	r := *v.Result
	if r.Mode != mode {
		return reject("mode_mismatch")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO arena.player_profile (user_id) VALUES ($1) ON CONFLICT DO NOTHING`, uid); err != nil {
		return nil, err
	}
	var xp int64
	var xpToday int
	var xpDay sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT xp, xp_today, xp_day::text FROM arena.player_profile WHERE user_id = $1 FOR UPDATE`, uid).
		Scan(&xp, &xpToday, &xpDay); err != nil {
		return nil, err
	}
	out := &Outcome{Status: "verified", Unlocked: []string{}}
	if r.Counts() {
		all, err := loadStats(ctx, tx, uid, true)
		if err != nil {
			return nil, err
		}
		s := all[r.Mode]
		s.Add(r)
		all[r.Mode] = s
		if err := saveStats(ctx, tx, uid, r.Mode, s); err != nil {
			return nil, err
		}
		prev, err := loadAchievements(ctx, tx, uid)
		if err != nil {
			return nil, err
		}
		changed, unlocked := progression.Progress(prev, r, all)
		for id, p := range changed {
			if _, err := tx.ExecContext(ctx, `INSERT INTO arena.player_achievement AS a (user_id, achievement_id, progress, unlocked_at)
				VALUES ($1, $2, $3, CASE WHEN $3 >= (SELECT target FROM arena.achievement WHERE id = $2) THEN now() END)
				ON CONFLICT (user_id, achievement_id) DO UPDATE SET progress = excluded.progress,
					unlocked_at = coalesce(a.unlocked_at, excluded.unlocked_at)`, uid, id, p); err != nil {
				return nil, err
			}
		}
		if unlocked != nil {
			out.Unlocked = unlocked
		}
		today := progression.Day(now)
		award, newToday := progression.ApplyDailyCap(xpToday, xpDay.String, today, progression.XP(r))
		xp += int64(award)
		out.XPAwarded = award
		if _, err := tx.ExecContext(ctx, `UPDATE arena.player_profile SET xp = $2, account_level = $3, xp_today = $4, xp_day = $5::date, updated_at = now()
			WHERE user_id = $1`, uid, xp, progression.LevelForXP(xp), newToday, today); err != nil {
			return nil, err
		}
	} else {
		out.Reason = "too_short"
	}
	out.Level = progression.LevelForXP(xp)
	result, _ := json.Marshal(map[string]any{"result": r, "unlocked": out.Unlocked, "sim_version": v.SimVersion})
	if _, err := tx.ExecContext(ctx, `UPDATE arena.single_player_run SET status = 'verified', verified_score = $2, level_reached = $3,
			duration_ticks = $4, result = $5, xp_awarded = $6, verified_at = now() WHERE id = $1`,
		v.RunID, r.Score, r.LevelReached, r.Ticks, result, out.XPAwarded); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

type execQuerier interface {
	querier
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

const statsCols = `mode, matches_played, wins, top3, best_score, highest_level, pellets, ghosts_eaten, rivals_eaten, deaths, play_ticks`

func loadStats(ctx context.Context, q execQuerier, uid string, lock bool) (map[string]progression.Stats, error) {
	sqlText := `SELECT ` + statsCols + ` FROM arena.player_stats WHERE user_id = $1`
	if lock {
		sqlText += ` ORDER BY mode FOR UPDATE`
	}
	rows, err := q.QueryContext(ctx, sqlText, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[string]progression.Stats{}
	for rows.Next() {
		var m string
		var s progression.Stats
		if err := rows.Scan(&m, &s.MatchesPlayed, &s.Wins, &s.Top3, &s.BestScore, &s.HighestLevel, &s.Pellets,
			&s.GhostsEaten, &s.RivalsEaten, &s.Deaths, &s.PlayTicks); err != nil {
			return nil, err
		}
		all[m] = s
	}
	return all, rows.Err()
}

func saveStats(ctx context.Context, q execQuerier, uid, mode string, s progression.Stats) error {
	_, err := q.ExecContext(ctx, `INSERT INTO arena.player_stats (user_id, `+statsCols+`, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, now())
		ON CONFLICT (user_id, mode) DO UPDATE SET matches_played = excluded.matches_played, wins = excluded.wins,
			top3 = excluded.top3, best_score = excluded.best_score, highest_level = excluded.highest_level,
			pellets = excluded.pellets, ghosts_eaten = excluded.ghosts_eaten, rivals_eaten = excluded.rivals_eaten,
			deaths = excluded.deaths, play_ticks = excluded.play_ticks, updated_at = now()`,
		uid, mode, s.MatchesPlayed, s.Wins, s.Top3, s.BestScore, s.HighestLevel, s.Pellets, s.GhostsEaten,
		s.RivalsEaten, s.Deaths, s.PlayTicks)
	return err
}

func loadAchievements(ctx context.Context, q execQuerier, uid string) (map[string]int, error) {
	rows, err := q.QueryContext(ctx, `SELECT achievement_id, progress FROM arena.player_achievement WHERE user_id = $1 ORDER BY achievement_id FOR UPDATE`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var p int
		if err := rows.Scan(&id, &p); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}

// AchievementState is one catalogue entry with the player's progress.
type AchievementState struct {
	ID             string     `json:"id"`
	NameKey        string     `json:"name_key"`
	DescriptionKey string     `json:"description_key"`
	Target         int        `json:"target"`
	Progress       int        `json:"progress"`
	UnlockedAt     *time.Time `json:"unlocked_at"`
}

// Progress is what progress_get returns.
type Progress struct {
	AccountLevel  int                          `json:"account_level"`
	XP            int64                        `json:"xp"`
	LevelXP       int64                        `json:"level_xp"` // total XP where the current level starts
	NextLevelXP   int64                        `json:"next_level_xp"`
	XPToday       int                          `json:"xp_today"`
	DailyCap      int                          `json:"daily_cap"`
	Stats         map[string]progression.Stats `json:"stats"`
	Achievements  []AchievementState           `json:"achievements"`
	PendingRuns   int                          `json:"pending_runs"`
	MinRunSeconds int                          `json:"min_run_seconds"`
}

// LevelInfo reads the stored XP and level of a user (0, 1 if no profile).
func levelInfo(ctx context.Context, q querier, uid string, now time.Time) (xp int64, xpToday int, err error) {
	var day sql.NullString
	err = q.QueryRowContext(ctx, `SELECT xp, xp_today, xp_day::text FROM arena.player_profile WHERE user_id = $1`, uid).Scan(&xp, &xpToday, &day)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	if day.String != progression.Day(now) {
		xpToday = 0
	}
	return xp, xpToday, err
}

// GetProgress assembles a user's level, stats and achievements.
func GetProgress(ctx context.Context, db *sql.DB, uid string, now time.Time) (*Progress, error) {
	xp, xpToday, err := levelInfo(ctx, db, uid, now)
	if err != nil {
		return nil, err
	}
	l := progression.LevelForXP(xp)
	p := &Progress{AccountLevel: l, XP: xp, LevelXP: progression.XPForLevel(l), NextLevelXP: progression.XPForLevel(l + 1),
		XPToday: xpToday, DailyCap: progression.DailyCap, MinRunSeconds: progression.MinTicks / 30}
	if l >= progression.MaxLevel {
		p.NextLevelXP = p.LevelXP
	}
	if p.Stats, err = StatsOf(ctx, db, uid); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT a.id, a.name_key, a.description_key, a.target, coalesce(pa.progress, 0), pa.unlocked_at
		FROM arena.achievement a LEFT JOIN arena.player_achievement pa ON pa.achievement_id = a.id AND pa.user_id = $1
		WHERE NOT a.hidden OR pa.unlocked_at IS NOT NULL ORDER BY a.id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	p.Achievements = []AchievementState{}
	for rows.Next() {
		var a AchievementState
		var at sql.NullTime
		if err := rows.Scan(&a.ID, &a.NameKey, &a.DescriptionKey, &a.Target, &a.Progress, &at); err != nil {
			return nil, err
		}
		if at.Valid {
			a.UnlockedAt = &at.Time
		}
		p.Achievements = append(p.Achievements, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	err = db.QueryRowContext(ctx, `SELECT count(*) FROM arena.single_player_run WHERE user_id = $1 AND status IN ('pending', 'verifying')`, uid).Scan(&p.PendingRuns)
	return p, err
}

// StatsOf returns every mode's stats (zero rows for modes not played).
func StatsOf(ctx context.Context, db *sql.DB, uid string) (map[string]progression.Stats, error) {
	all, err := loadStats(ctx, db, uid, false)
	if err != nil {
		return nil, err
	}
	for _, m := range modes {
		if _, ok := all[m]; !ok {
			all[m] = progression.Stats{}
		}
	}
	return all, nil
}

// HasProgress reports whether an account has anything worth keeping: XP,
// any run, stats or achievements (used before an account is discarded by a
// transfer claim).
func HasProgress(ctx context.Context, db *sql.DB, uid string) (bool, error) {
	var has bool
	err := db.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM arena.player_profile WHERE user_id = $1 AND xp > 0)
		OR EXISTS (SELECT 1 FROM arena.single_player_run WHERE user_id = $1)
		OR EXISTS (SELECT 1 FROM arena.player_stats WHERE user_id = $1)
		OR EXISTS (SELECT 1 FROM arena.player_achievement WHERE user_id = $1)`, uid).Scan(&has)
	return has, err
}

// DeleteReplays removes the stored replays of a user's runs (the runs go
// with the account by ON DELETE CASCADE; replays have no user column).
func DeleteReplays(ctx context.Context, db *sql.DB, uid string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `DELETE FROM arena.single_player_run WHERE user_id = $1 RETURNING replay_id`, uid)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM arena.replay WHERE id = $1`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IsValidation tells request errors from internal ones.
func IsValidation(err error) bool {
	for _, e := range []error{ErrPayload, ErrRunID, ErrReplay, ErrTooLarge, ErrMode} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}
