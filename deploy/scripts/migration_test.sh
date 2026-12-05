#!/usr/bin/env bash
# Migration test (Phase 5.2, docs/04-database-schema.md §7) on a throwaway
# database: Nakama's tables, then every arena migration up -> down one step
# at a time to 0 -> up again. Checks:
#   * the arena schema after the second "up" equals the first (pg_dump diff);
#   * down to 0 removes schema "arena" and leaves Nakama's tables alone;
#   * player_profile: foreign key to public.users, ON DELETE CASCADE, CHECKs.
# Uses its own compose project and volume; the dev stack is not touched.
# Needs the pacman-arena/nakama:dev image (dev_up.sh or compose build).
set -euo pipefail
DEPLOY="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
ENV_FILE="$WORK/test.env"
umask 077
{
	echo "POSTGRES_PASSWORD=$(openssl rand -hex 16)"
} > "$ENV_FILE"
export ARENA_ENV_FILE="$ENV_FILE"
P=(docker compose -p pacman-arena-migtest -f "$DEPLOY/docker-compose.yml")
cleanup() { "${P[@]}" down --volumes >/dev/null 2>&1 || true; rm -r -- "$WORK"; }
trap cleanup EXIT

migrate() {
	"${P[@]}" run --rm --no-deps -T --entrypoint sh migrate -ec \
		"export PGPASSWORD=\"\$POSTGRES_PASSWORD\"; sh /scripts/migrate.sh /migrations $*"
}
sql() { "${P[@]}" exec -T postgres psql -X -q -v ON_ERROR_STOP=1 -U postgres -d nakama -tA "$@"; }
dump() { "${P[@]}" exec -T postgres pg_dump -U postgres -d nakama --schema-only -n arena | grep -v -e '^--' -e '^$' -e '^\\'; }
nakama_tables() { sql -c "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'"; }
fail() { echo "MIGRATION TEST FAILED: $*" >&2; exit 1; }

"${P[@]}" up -d --wait postgres >/dev/null
"${P[@]}" run --rm --no-deps -T nakama-migrate >/dev/null
NK=$(nakama_tables)
LATEST=$(ls "$DEPLOY/../migrations"/[0-9][0-9][0-9][0-9]_*.up.sql | wc -l)

migrate up
[ "$(migrate status | tail -1)" = "arena schema version $LATEST" ] || fail "up did not reach $LATEST"
dump > "$WORK/first.sql"

for ((v = LATEST - 1; v >= 0; v--)); do
	migrate down "$v" >/dev/null
	[ "$(migrate status | tail -1)" = "arena schema version $v" ] || fail "down did not reach $v"
done
[ -z "$(sql -c "SELECT 1 FROM pg_namespace WHERE nspname = 'arena'")" ] || fail "schema arena left after down to 0"
[ "$(nakama_tables)" = "$NK" ] || fail "Nakama's tables changed"

migrate up >/dev/null
dump > "$WORK/second.sql"
diff -u "$WORK/first.sql" "$WORK/second.sql" || fail "schema differs after up -> down -> up"

# player_profile constraints.
U=$(sql -c "INSERT INTO public.users (id, username) VALUES (gen_random_uuid(), 'migtest') RETURNING id" | head -1)
sql -c "INSERT INTO arena.player_profile (user_id) VALUES ('$U')"
[ "$(sql -c "SELECT account_level, xp, equipped_skin, settings FROM arena.player_profile WHERE user_id = '$U'")" = "1|0|default|{}" ] \
	|| fail "profile defaults"
if sql -c "INSERT INTO arena.player_profile (user_id) VALUES (gen_random_uuid())" 2>/dev/null; then fail "FK to public.users not enforced"; fi
if sql -c "UPDATE arena.player_profile SET xp = -1 WHERE user_id = '$U'" 2>/dev/null; then fail "CHECK xp >= 0 not enforced"; fi
sql -c "DELETE FROM public.users WHERE id = '$U'"
[ "$(sql -c "SELECT count(*) FROM arena.player_profile")" = "0" ] || fail "ON DELETE CASCADE"

# Phase 7 tables: cascade on account deletion, one submission per replay,
# reject reason exactly when rejected, the achievement catalogue is seeded.
U=$(sql -c "INSERT INTO public.users (id, username) VALUES (gen_random_uuid(), 'migtest7') RETURNING id" | head -1)
R=$(sql -c "INSERT INTO arena.replay (id, kind, sim_version, gen_version, size_bytes, sha256, data)
	VALUES (gen_random_uuid(), 'single_player', 4, 1, 4, sha256('x'::bytea), 'x'::bytea) RETURNING id" | head -1)
sql -c "INSERT INTO arena.single_player_run (id, user_id, mode, claimed_score, replay_id, status) VALUES (gen_random_uuid(), '$U', 'classic', 10, '$R', 'pending')"
sql -c "INSERT INTO arena.player_stats (user_id, mode) VALUES ('$U', 'arena')"
sql -c "INSERT INTO arena.player_achievement (user_id, achievement_id, progress) VALUES ('$U', 'first_run', 1)"
sql -c "INSERT INTO arena.account_transfer (code_hash, user_id, expires_at) VALUES (sha256('c'::bytea), '$U', now() + interval '10 minutes')"
if sql -c "INSERT INTO arena.replay (id, kind, sim_version, gen_version, size_bytes, sha256, data)
	VALUES (gen_random_uuid(), 'single_player', 4, 1, 4, sha256('x'::bytea), 'x'::bytea)" 2>/dev/null; then fail "replay sha256 not unique"; fi
if sql -c "UPDATE arena.single_player_run SET status = 'rejected' WHERE user_id = '$U'" 2>/dev/null; then fail "rejected without a reason"; fi
if sql -c "INSERT INTO arena.player_stats (user_id, mode) VALUES ('$U', 'daily')" 2>/dev/null; then fail "unknown stats mode accepted"; fi
[ "$(sql -c "SELECT count(*) FROM arena.achievement")" = "8" ] || fail "achievement catalogue"
sql -c "DELETE FROM public.users WHERE id = '$U'"
for t in single_player_run player_stats player_achievement account_transfer; do
	[ "$(sql -c "SELECT count(*) FROM arena.$t")" = "0" ] || fail "ON DELETE CASCADE ($t)"
done

echo "migration test passed: versions 0..$LATEST, up -> down -> up identical, Nakama tables untouched ($NK), profile and Phase 7 constraints hold"
