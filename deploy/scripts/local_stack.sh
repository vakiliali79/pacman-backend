#!/usr/bin/env bash
# Local development stack WITHOUT Docker: PostgreSQL + Nakama (with the arena
# plugin) on this machine. For development/CI only. Never run against a VPS.
#   NAKAMA_BIN=/path/to/nakama ./deploy/scripts/local_stack.sh
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
DATA="${DATA_DIR:-/tmp/pacman-arena-nakama}"
DB="${DB_ADDR:-postgres:localdev@127.0.0.1:5432/nakama}"
: "${NAKAMA_BIN:?set NAKAMA_BIN}"
mkdir -p "$DATA/modules"
(cd "$ROOT/nakama" && go build -trimpath -buildmode=plugin -o "$DATA/modules/arena.so" .)
"$NAKAMA_BIN" migrate up --database.address "$DB"
# Schema "arena" after Nakama's tables (it references public.users).
[[ "$DB" =~ ^([^:]+):([^@]*)@([^:/]+):([0-9]+)/(.+)$ ]] || { echo "DB_ADDR must be user:pass@host:port/db" >&2; exit 2; }
PGUSER="${BASH_REMATCH[1]}" PGPASSWORD="${BASH_REMATCH[2]}" PGHOST="${BASH_REMATCH[3]}" \
  PGPORT="${BASH_REMATCH[4]}" PGDATABASE="${BASH_REMATCH[5]}" sh "$ROOT/deploy/scripts/migrate.sh" "$ROOT/migrations" up
exec "$NAKAMA_BIN" --name nakama1 --database.address "$DB" --data_dir "$DATA" \
  --runtime.path "$DATA/modules" --runtime.env "ARENA_TICKET_SECRET=${ARENA_TICKET_SECRET:-dev-secret}" \
  --runtime.env "ARENA_REMOTE_CONFIG=${ARENA_REMOTE_CONFIG:-$ROOT/config/remote_config.json}" \
  --matchmaker.interval_sec 1 --logger.level INFO
