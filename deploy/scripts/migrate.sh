#!/bin/sh
# Applies the "arena" schema migrations (docs/04-database-schema.md §7).
#   migrate.sh DIR up            apply every NNNN_*.up.sql above the current version
#   migrate.sh DIR down [N]      roll back to version N (default: one step back)
#   migrate.sh DIR status        print the current version
# Connection from the standard PG* environment variables. Each migration runs
# in one transaction together with its arena.schema_migration bookkeeping, so
# a failed file leaves the database at the previous version.
# POSIX sh: it runs inside the postgres:16-alpine image.
set -eu
DIR="${1:?migrations directory}"
CMD="${2:-up}"
PSQL="psql -X -q -v ON_ERROR_STOP=1"

current() {
	# Two queries: PostgreSQL resolves every table in a statement before
	# running it, so one CASE cannot guard a missing table.
	if [ -z "$($PSQL -tA -c "SELECT to_regclass('arena.schema_migration')")" ]; then
		echo 0
	else
		$PSQL -tA -c "SELECT coalesce(max(version), 0) FROM arena.schema_migration"
	fi
}

version_of() { basename "$1" | sed 's/_.*//' | sed 's/^0*//'; }

case "$CMD" in
status)
	echo "arena schema version $(current)"
	;;
up)
	cur=$(current)
	for f in $(ls "$DIR"/[0-9][0-9][0-9][0-9]_*.up.sql | sort); do
		v=$(version_of "$f")
		[ "$v" -le "$cur" ] && continue
		echo "migrate: up $v ($(basename "$f"))"
		{ cat "$f"; echo; echo "INSERT INTO arena.schema_migration (version) VALUES ($v) ON CONFLICT DO NOTHING;"; } \
			| $PSQL --single-transaction -f -
	done
	echo "migrate: at version $(current)"
	;;
down)
	cur=$(current)
	target="${3:-$((cur - 1))}"
	[ "$target" -lt 0 ] && target=0
	for f in $(ls "$DIR"/[0-9][0-9][0-9][0-9]_*.down.sql | sort -r); do
		v=$(version_of "$f")
		{ [ "$v" -gt "$cur" ] || [ "$v" -le "$target" ]; } && continue
		echo "migrate: down $v ($(basename "$f"))"
		{ echo "DELETE FROM arena.schema_migration WHERE version = $v;"; cat "$f"; } \
			| $PSQL --single-transaction -f -
	done
	echo "migrate: at version $(current)"
	;;
*)
	echo "usage: migrate.sh DIR up|down [N]|status" >&2
	exit 2
	;;
esac
