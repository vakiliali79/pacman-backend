#!/usr/bin/env bash
# Integration tests against the running dev stack (deploy/scripts/dev_up.sh).
# Runs the Go tests tagged "integration", then database checks that the API
# cannot show (one arena profile per account).
#   deploy/scripts/integration_test.sh [go test args, e.g. -run Profile]
set -euo pipefail
DEPLOY="$(cd "$(dirname "$0")/.." && pwd)"
set -a
# shellcheck disable=SC1091
. "$DEPLOY/dev.env"
set +a
export ARENA_API="${ARENA_API:-http://127.0.0.1:7350}"
export NO_PROXY="127.0.0.1,localhost${NO_PROXY:+,$NO_PROXY}" no_proxy="127.0.0.1,localhost${no_proxy:+,$no_proxy}"

(cd "$DEPLOY/../nakama" && go test -count=1 -tags integration ./integration/ "$@")

sql() { docker compose -f "$DEPLOY/docker-compose.yml" exec -T postgres psql -X -U postgres -d nakama -tA -c "$1"; }
missing=$(sql "SELECT count(*) FROM public.users u LEFT JOIN arena.player_profile p ON p.user_id = u.id
	WHERE p.user_id IS NULL AND u.id <> '00000000-0000-0000-0000-000000000000' AND u.username NOT LIKE 'migtest%'
	AND EXISTS (SELECT 1 FROM public.user_device d WHERE d.user_id = u.id AND d.id LIKE 'itest-%')")
if [ "$missing" != "0" ]; then
	echo "INTEGRATION FAILED: $missing test accounts without an arena profile" >&2
	exit 1
fi
echo "integration: every test account has an arena profile ($(sql "SELECT count(*) FROM arena.player_profile") profiles)"
