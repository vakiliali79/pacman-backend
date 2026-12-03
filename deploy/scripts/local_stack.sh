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
exec "$NAKAMA_BIN" --name nakama1 --database.address "$DB" --data_dir "$DATA" \
  --runtime.path "$DATA/modules" --runtime.env "ARENA_TICKET_SECRET=${ARENA_TICKET_SECRET:-dev-secret}" \
  --matchmaker.interval_sec 1 --logger.level INFO
