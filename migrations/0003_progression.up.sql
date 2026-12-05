-- Phase 7: accounts, progression & social (docs/04-database-schema.md §3).
-- Offline runs are verified by re-simulation before they count; XP, stats
-- and achievements are written only from a verifier verdict (§5).
-- Differences from §3 (documented there): single_player_run takes the modes
-- played offline today and has no daily_day yet (Daily Challenge, Phase 8);
-- replay.sha256 is unique; audit_event has no match link yet; new
-- account_transfer.

CREATE TABLE arena.player_stats (
  user_id        uuid   NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  mode           text   NOT NULL CHECK (mode IN ('classic', 'arena', 'large_arena')),
  matches_played int    NOT NULL DEFAULT 0 CHECK (matches_played >= 0),
  wins           int    NOT NULL DEFAULT 0 CHECK (wins >= 0),
  top3           int    NOT NULL DEFAULT 0 CHECK (top3 >= 0),
  best_score     bigint NOT NULL DEFAULT 0 CHECK (best_score >= 0),
  highest_level  int    NOT NULL DEFAULT 0 CHECK (highest_level >= 0),
  pellets        bigint NOT NULL DEFAULT 0 CHECK (pellets >= 0),
  ghosts_eaten   bigint NOT NULL DEFAULT 0 CHECK (ghosts_eaten >= 0),
  rivals_eaten   bigint NOT NULL DEFAULT 0 CHECK (rivals_eaten >= 0),
  deaths         bigint NOT NULL DEFAULT 0 CHECK (deaths >= 0),
  play_ticks     bigint NOT NULL DEFAULT 0 CHECK (play_ticks >= 0),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, mode)
);

CREATE TABLE arena.replay (
  id           uuid PRIMARY KEY,
  kind         text NOT NULL CHECK (kind IN ('match', 'single_player')),
  sim_version  int  NOT NULL,
  gen_version  int  NOT NULL,
  size_bytes   int  NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 262144),
  sha256       bytea NOT NULL UNIQUE CHECK (length(sha256) = 32),
  storage_path text,
  data         bytea,
  created_at   timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz,
  CHECK (storage_path IS NOT NULL OR data IS NOT NULL)
);

CREATE TABLE arena.single_player_run (
  id             uuid PRIMARY KEY,                    -- chosen by the client: idempotent submit
  user_id        uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  mode           text NOT NULL CHECK (mode IN ('classic', 'arena', 'large_arena')),
  bot_skill      smallint NOT NULL DEFAULT -1 CHECK (bot_skill BETWEEN -1 AND 7),
  claimed_score  bigint NOT NULL,                     -- what the client says (never trusted)
  verified_score bigint,                              -- what the verifier computed
  level_reached  int,
  duration_ticks int,
  result         jsonb,                               -- the verifier's summary of the player's game
  xp_awarded     int NOT NULL DEFAULT 0 CHECK (xp_awarded >= 0),
  replay_id      uuid NOT NULL REFERENCES arena.replay(id),
  status         text NOT NULL CHECK (status IN ('pending', 'verifying', 'verified', 'rejected')),
  reject_reason  text,
  attempts       smallint NOT NULL DEFAULT 0,
  claimed_at     timestamptz,
  submitted_at   timestamptz NOT NULL DEFAULT now(),
  verified_at    timestamptz,
  CHECK ((status = 'rejected') = (reject_reason IS NOT NULL))
);
CREATE INDEX run_queue_idx ON arena.single_player_run (status, submitted_at) WHERE status IN ('pending', 'verifying');
CREATE INDEX run_user_idx ON arena.single_player_run (user_id, submitted_at DESC);

CREATE TABLE arena.achievement (
  id              text PRIMARY KEY,
  name_key        text NOT NULL,
  description_key text NOT NULL,
  target          int  NOT NULL DEFAULT 1 CHECK (target >= 1),
  reward          jsonb NOT NULL DEFAULT '{}'::jsonb,
  hidden          boolean NOT NULL DEFAULT false
);
CREATE TABLE arena.player_achievement (
  user_id        uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  achievement_id text NOT NULL REFERENCES arena.achievement(id),
  progress       int  NOT NULL DEFAULT 0 CHECK (progress >= 0),
  unlocked_at    timestamptz,
  PRIMARY KEY (user_id, achievement_id)
);

-- The catalogue; the rules live in nakama/internal/progression (same ids).
INSERT INTO arena.achievement (id, name_key, description_key, target) VALUES
  ('first_run',        'ach_first_run',        'ach_first_run_desc',        1),
  ('runs_50',          'ach_runs_50',          'ach_runs_50_desc',          50),
  ('classic_10k',      'ach_classic_10k',      'ach_classic_10k_desc',      1),
  ('classic_level_5',  'ach_classic_level_5',  'ach_classic_level_5_desc',  1),
  ('arena_win',        'ach_arena_win',        'ach_arena_win_desc',        1),
  ('large_arena_win',  'ach_large_arena_win',  'ach_large_arena_win_desc',  1),
  ('ghosts_100',       'ach_ghosts_100',       'ach_ghosts_100_desc',       100),
  ('pellets_5000',     'ach_pellets_5000',     'ach_pellets_5000_desc',     5000);

CREATE TABLE arena.audit_event (
  id         bigserial PRIMARY KEY,
  user_id    uuid REFERENCES public.users(id) ON DELETE SET NULL,
  match_id   uuid,                                    -- FK to arena.match when online matches exist
  kind       text NOT NULL,                           -- run_rejected, transfer_claim_failed, ...
  severity   smallint NOT NULL DEFAULT 1,
  details    jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_user_idx ON arena.audit_event (user_id, kind, created_at DESC);

-- One-time codes that move an account to another device (Phase 7, D2).
CREATE TABLE arena.account_transfer (
  code_hash  bytea PRIMARY KEY CHECK (length(code_hash) = 32),   -- sha256 of the code; the code is never stored
  user_id    uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  CHECK (expires_at > created_at)
);
CREATE INDEX transfer_user_idx ON arena.account_transfer (user_id);
