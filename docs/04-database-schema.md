# 04 — Database Schema

Status: **Approved. Built so far: `0001_init` (schema `arena` + migration table, Phase 0), `0002_player_profile` (Phase 5.2)**. Other tables arrive with their features.  ·  AD-5: Nakama's PostgreSQL database, our tables in schema `arena`

## 1. Ownership

| Data | Where | Why |
|------|-------|-----|
| Accounts, devices, linked Google IDs, sessions, display names | Nakama built-in (`public.users`, `public.user_device`, …) | Don't re-invent identity. |
| Leaderboards & records | Nakama leaderboards, created `authoritative = true` | Ranking, pagination, around-me queries, resets for free; clients cannot write. |
| Friends, notifications | Nakama built-in | — |
| Everything game-specific (profiles, stats, matches, ratings, runs, replays, fleet) | **Our schema `arena`** | Relational queries, constraints, transactions, our migrations. |

Nakama's tables are never altered. Our migrations (`migrations/*.sql`) touch only `arena` and run before Nakama starts. All writes go through the Go module inside transactions; clients have no direct DB access. `user_id` references Nakama's `users.id` (UUID).

## 2. Entity overview

```
users (nakama) 1─1 player_profile
              1─* player_stats (per mode)
              1─* rating (per queue × season)
              1─* match_participant *─1 match *─1 arena_server
              1─* single_player_run ─ replay
              1─* player_achievement *─1 achievement
season 1─* rating ; daily_challenge 1─* single_player_run
audit_event → users / match
```

## 3. DDL (PostgreSQL 15+)

```sql
CREATE SCHEMA IF NOT EXISTS arena;

-- ---------- Profiles ----------
CREATE TABLE arena.player_profile (
  user_id          uuid PRIMARY KEY REFERENCES public.users(id) ON DELETE CASCADE,
  account_level    int  NOT NULL DEFAULT 1 CHECK (account_level >= 1),
  xp               bigint NOT NULL DEFAULT 0 CHECK (xp >= 0),
  xp_today         int  NOT NULL DEFAULT 0,
  xp_day           date,
  equipped_skin    text NOT NULL DEFAULT 'default',
  equipped_trail   text NOT NULL DEFAULT 'none',
  unlocked_cosmetics text[] NOT NULL DEFAULT '{}',
  country          char(2),
  settings         jsonb NOT NULL DEFAULT '{}'::jsonb,   -- synced client prefs (non-critical)
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

-- ---------- Seasons & ratings ----------
CREATE TABLE arena.season (
  id         serial PRIMARY KEY,
  name       text NOT NULL,
  starts_at  timestamptz NOT NULL,
  ends_at    timestamptz NOT NULL,
  status     text NOT NULL CHECK (status IN ('scheduled','active','closed')),
  CHECK (ends_at > starts_at)
);
CREATE UNIQUE INDEX one_active_season ON arena.season ((status)) WHERE status = 'active';

CREATE TABLE arena.rating (
  user_id     uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  queue       text NOT NULL,                       -- 'ranked_ffa', 'ranked_team2', ...
  season_id   int  NOT NULL REFERENCES arena.season(id),
  mu          double precision NOT NULL DEFAULT 25.0,
  sigma       double precision NOT NULL DEFAULT 8.333,
  ordinal     double precision GENERATED ALWAYS AS (mu - 3 * sigma) STORED,
  matches     int NOT NULL DEFAULT 0,
  wins        int NOT NULL DEFAULT 0,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, queue, season_id)
);
CREATE INDEX rating_rank_idx ON arena.rating (queue, season_id, ordinal DESC);

-- ---------- Fleet ----------
CREATE TABLE arena.arena_server (
  id              text PRIMARY KEY,                  -- stable per process: host:port
  host            text NOT NULL,
  port            int  NOT NULL,
  region          text NOT NULL,
  build_version   text NOT NULL,
  sim_version     int  NOT NULL,
  capacity_slots  int  NOT NULL,
  reserved_slots  int  NOT NULL DEFAULT 0,
  active_matches  int  NOT NULL DEFAULT 0,
  status          text NOT NULL CHECK (status IN ('active','draining','dead')),
  tick_p99_us     int,
  last_heartbeat  timestamptz NOT NULL
);
CREATE INDEX arena_server_alloc_idx ON arena.arena_server (sim_version, region, status, last_heartbeat);

-- ---------- Matches ----------
CREATE TABLE arena.match (
  id               uuid PRIMARY KEY,
  queue            text NOT NULL,                    -- casual_ffa, ranked_ffa, private, ...
  mode             text NOT NULL,                    -- arena_ffa, team_arena, last_pac_standing
  ranked           boolean NOT NULL,
  season_id        int REFERENCES arena.season(id),
  sim_version      int  NOT NULL,
  gen_version      int  NOT NULL,
  ruleset_version  int  NOT NULL,
  seed             bigint NOT NULL,
  config_hash      bytea NOT NULL,                   -- hash of signed MatchConfig
  arena_server_id  text REFERENCES arena.arena_server(id),
  status           text NOT NULL CHECK (status IN ('allocated','running','completed','aborted')),
  abort_reason     text,
  created_at       timestamptz NOT NULL DEFAULT now(),
  started_at       timestamptz,
  ended_at         timestamptz,
  duration_ticks   int,
  final_state_hash bytea,
  replay_id        uuid                              -- FK added below
);
CREATE INDEX match_status_idx  ON arena.match (status, created_at);
CREATE INDEX match_server_idx  ON arena.match (arena_server_id) WHERE status IN ('allocated','running');

CREATE TABLE arena.match_participant (
  match_id          uuid NOT NULL REFERENCES arena.match(id) ON DELETE CASCADE,
  slot              smallint NOT NULL CHECK (slot BETWEEN 0 AND 7),
  user_id           uuid REFERENCES public.users(id) ON DELETE SET NULL,  -- NULL for bots
  is_bot            boolean NOT NULL,
  bot_profile       text,
  team              smallint,
  placement         smallint,
  score             int NOT NULL DEFAULT 0,
  pellets           int NOT NULL DEFAULT 0,
  power_orbs        int NOT NULL DEFAULT 0,
  ghosts_eaten      int NOT NULL DEFAULT 0,
  rivals_eaten      int NOT NULL DEFAULT 0,
  deaths            int NOT NULL DEFAULT 0,
  disconnects       int NOT NULL DEFAULT 0,
  connected_ticks   int NOT NULL DEFAULT 0,
  left_early        boolean NOT NULL DEFAULT false,
  rating_mu_before  double precision, rating_sigma_before double precision,
  rating_mu_after   double precision, rating_sigma_after  double precision,
  xp_awarded        int NOT NULL DEFAULT 0,
  PRIMARY KEY (match_id, slot),
  CHECK (NOT is_bot OR user_id IS NULL)   -- bots never have a user; humans may become NULL after account deletion
);
CREATE INDEX participant_user_idx ON arena.match_participant (user_id, match_id);
-- active-match lookup for reconnection
CREATE INDEX participant_active_idx ON arena.match_participant (user_id) WHERE placement IS NULL;

-- ---------- Aggregated stats ----------
CREATE TABLE arena.player_stats (
  user_id             uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  mode                text NOT NULL,                 -- classic, daily, arena_ffa, ...
  matches_played      int    NOT NULL DEFAULT 0,
  wins                int    NOT NULL DEFAULT 0,
  top3                int    NOT NULL DEFAULT 0,
  best_score          bigint NOT NULL DEFAULT 0,
  highest_level       int    NOT NULL DEFAULT 0,
  pellets             bigint NOT NULL DEFAULT 0,
  ghosts_eaten        bigint NOT NULL DEFAULT 0,
  rivals_eaten        bigint NOT NULL DEFAULT 0,
  deaths              bigint NOT NULL DEFAULT 0,
  play_ticks          bigint NOT NULL DEFAULT 0,
  updated_at          timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, mode)
);

-- ---------- Replays & single-player runs ----------
CREATE TABLE arena.replay (
  id            uuid PRIMARY KEY,
  kind          text NOT NULL CHECK (kind IN ('match','single_player')),
  sim_version   int NOT NULL,
  gen_version   int NOT NULL,
  size_bytes    int NOT NULL CHECK (size_bytes <= 262144),
  sha256        bytea NOT NULL,
  storage_path  text,                                -- file on disk/object storage; or:
  data          bytea,                               -- inline when small (< 32 KB)
  created_at    timestamptz NOT NULL DEFAULT now(),
  expires_at    timestamptz,                         -- retention policy
  CHECK (storage_path IS NOT NULL OR data IS NOT NULL)
);
ALTER TABLE arena.match ADD CONSTRAINT match_replay_fk FOREIGN KEY (replay_id) REFERENCES arena.replay(id);

CREATE TABLE arena.daily_challenge (
  day          date PRIMARY KEY,
  seed         bigint NOT NULL,
  gen_version  int NOT NULL,
  sim_version  int NOT NULL,
  ruleset      text NOT NULL,
  variant      text
);

CREATE TABLE arena.single_player_run (
  id                uuid PRIMARY KEY,
  user_id           uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  mode              text NOT NULL CHECK (mode IN ('classic','daily')),
  daily_day         date REFERENCES arena.daily_challenge(day),
  run_seed          bigint NOT NULL,
  claimed_score     bigint NOT NULL,                 -- what the client says (never trusted)
  verified_score    bigint,                          -- what the verifier computed
  level_reached     int,
  duration_ticks    int,
  replay_id         uuid NOT NULL REFERENCES arena.replay(id),
  status            text NOT NULL CHECK (status IN ('pending','verifying','verified','rejected')),
  reject_reason     text,
  attempts          smallint NOT NULL DEFAULT 0,
  submitted_at      timestamptz NOT NULL DEFAULT now(),
  verified_at       timestamptz,
  CHECK (mode <> 'daily' OR daily_day IS NOT NULL)
);
CREATE INDEX run_queue_idx ON arena.single_player_run (status, submitted_at) WHERE status IN ('pending','verifying');
CREATE UNIQUE INDEX one_ranked_daily ON arena.single_player_run (user_id, daily_day) WHERE mode = 'daily';

-- ---------- Achievements ----------
CREATE TABLE arena.achievement (
  id           text PRIMARY KEY,
  name_key     text NOT NULL,                        -- localisation key
  description_key text NOT NULL,
  target       int NOT NULL DEFAULT 1,
  reward       jsonb NOT NULL DEFAULT '{}'::jsonb,
  hidden       boolean NOT NULL DEFAULT false
);
CREATE TABLE arena.player_achievement (
  user_id      uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  achievement_id text NOT NULL REFERENCES arena.achievement(id),
  progress     int NOT NULL DEFAULT 0,
  unlocked_at  timestamptz,
  PRIMARY KEY (user_id, achievement_id)
);

-- ---------- Integrity / anti-cheat ----------
CREATE TABLE arena.audit_event (
  id          bigserial PRIMARY KEY,
  user_id     uuid REFERENCES public.users(id) ON DELETE SET NULL,
  match_id    uuid REFERENCES arena.match(id) ON DELETE SET NULL,
  kind        text NOT NULL,                         -- replay_rejected, input_flood, dodge_pattern, ...
  severity    smallint NOT NULL DEFAULT 1,
  details     jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_user_idx ON arena.audit_event (user_id, created_at DESC);

-- ---------- Idempotency for server-to-server calls ----------
CREATE TABLE arena.processed_request (
  request_id   text PRIMARY KEY,                     -- e.g. 'result:'||match_id
  processed_at timestamptz NOT NULL DEFAULT now(),
  response     jsonb
);
```

## 4. Nakama leaderboards (created by the Go module at init, all `authoritative=true`)

| ID | Sort | Operator | Reset | Written by |
|----|------|----------|-------|------------|
| `classic_alltime` | desc | best | never | replay verifier verdict |
| `classic_weekly` | desc | best | `0 0 * * 1` | replay verifier verdict |
| `daily_challenge` | desc | best | `0 0 * * *` | replay verifier verdict (ranked attempt only) |
| `ranked_ffa_s{season}` | desc | set (ordinal × 1000) | per season | result ingestion |

Leaderboard metadata holds `{level_reached, run_id}` so entries link back to the verified run.

## 5. Key transactions

**Result ingestion** (`arena_report_result`, one DB transaction, idempotent via `processed_request`):
1. Verify HMAC, server identity, match `status = running`, participants equal to allocated slots, values in plausible ranges (score ≤ theoretical max for duration, etc.).
2. Update `match` (completed), insert/update `match_participant`.
3. Upsert `player_stats` for each human; award XP (daily cap); update `player_profile`.
4. Ranked: lock `rating` rows `FOR UPDATE` in user_id order (deadlock-free), compute OpenSkill, write before/after.
5. Write leaderboard records; release `reserved_slots` on `arena_server`.
6. Commit, then send Nakama notifications.

**Replay verification:** (client Phase 2 note: offline replays name a level *set* such as `classic:v1`, which the verifier expands into the level sequence, and carry one of three difficulty rulesets; leaderboard verification accepts only the default ruleset (Normal) — `ReplayVerifier.allowed_difficulties` — so Easy/Hard runs are rejected with `ruleset_not_allowed` and stay local.) Run row `pending` → Arena Server verifier claims with `UPDATE … SET status='verifying' … WHERE id = (SELECT id … FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING …` (via RPC) → re-simulates → posts verdict → `verified` + leaderboard write, or `rejected` + `audit_event`.

**As built in Phase 7** (migration `0003_progression`, `nakama/internal/runs`): single-player runs only (no online matches yet). Differences from §3:
* `single_player_run.mode` is `classic`, `arena` or `large_arena` (the modes played offline today); no `daily_day` (Daily Challenge is later). Extra columns: the client's run id (primary key, so a resend is idempotent), `bot_skill`, `claimed_score` (audit only), `verified_score`, `result` (jsonb computed by the verifier), `xp_awarded`, `attempts`, `claimed_at`; CHECK: `status = 'rejected'` exactly when `reject_reason` is set.
* `replay.sha256` is UNIQUE: a replay is accepted once across all accounts; size ≤ 256 KB.
* `audit_event` has no link to `match` yet.
* New `account_transfer (code_hash PK, user_id, created_at, expires_at, used_at)`: sha256 of the code only, 10-minute expiry, single use.
* `achievement` is seeded with 8 rows by the migration.
* The verifier is a headless Godot worker (`pacman-client/src/server/verify_main.gd`), not the Arena Server; it uses `run_claim` / `run_verdict` (server key). A claim older than 5 minutes is claimed again; after 3 attempts the run is rejected as `verifier_failed`.
* Besides the replay check, the verifier recomputes every bot decision (bots are deterministic from seed and slot) and rejects a replay whose recorded bot inputs differ (`bot_mismatch`), and accepts only each mode's own level.
* Progression (not leaderboards) accepts Easy, Normal and Hard; the leaderboard rule above (Normal only) still applies when leaderboards arrive.
* The verdict is applied in one transaction (run row locked, attempt checked): stats, achievements, XP after the daily cap (1500 per UTC day), level. A run shorter than 900 ticks is verified with 0 XP (`too_short`).

## 6. Retention & privacy
* Match replays kept 30 days (ranked: 90 days); single-player replays of leaderboard-top entries kept while on the board.
* Account deletion: Nakama `delete account` + `ON DELETE CASCADE / SET NULL` above; anonymised match rows remain for other players' history.
* As built (Phase 7): `account_delete` deletes replay rows, then the Nakama account; every `arena` table references `public.users` with `ON DELETE CASCADE`. `replay.expires_at` is set (30 days) but no purge job exists yet.
* Backups: nightly `pg_dump` (custom format) + weekly restore test; see `10-deployment-architecture.md`.

## 7. Migrations
Plain numbered SQL files (`0001_init.up.sql` / `.down.sql`) applied by `deploy/scripts/migrate.sh` (psql in a one-shot container; `up`, `down [N]`, `status`) after Nakama's own migrations and before Nakama starts; each file runs in one transaction with its version row in `arena.schema_migration (version int primary key, applied_at timestamptz)`. `deploy/scripts/migration_test.sh` (CI job `migrations`) applies Nakama's migrations, then up → down one step at a time to 0 → up on an empty database, diffs the `arena` schema dumps, checks that Nakama's tables are untouched, and checks the profile constraints and, from 0003, the Phase 7 constraints (cascade, replay uniqueness, rejected reason, stats mode, seeded achievements).
