-- Phase 5.2: player profile (docs/04-database-schema.md §3, "Profiles").
-- One row per Nakama user, created by the after-authenticate hook (5.3).
-- Display names stay in Nakama's users table.
CREATE TABLE arena.player_profile (
  user_id            uuid PRIMARY KEY REFERENCES public.users(id) ON DELETE CASCADE,
  account_level      int  NOT NULL DEFAULT 1 CHECK (account_level >= 1),
  xp                 bigint NOT NULL DEFAULT 0 CHECK (xp >= 0),
  xp_today           int  NOT NULL DEFAULT 0,
  xp_day             date,
  equipped_skin      text NOT NULL DEFAULT 'default',
  equipped_trail     text NOT NULL DEFAULT 'none',
  unlocked_cosmetics text[] NOT NULL DEFAULT '{}',
  country            char(2),
  settings           jsonb NOT NULL DEFAULT '{}'::jsonb,   -- synced client prefs (non-critical)
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now()
);
