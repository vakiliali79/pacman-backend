-- Phase 0: schema + migration bookkeeping only. Tables arrive with their
-- features (Phase 5+), following docs/04-database-schema.md.
CREATE SCHEMA IF NOT EXISTS arena;
CREATE TABLE IF NOT EXISTS arena.schema_migration (
  version    int PRIMARY KEY,
  applied_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO arena.schema_migration (version) VALUES (1) ON CONFLICT DO NOTHING;
