#!/usr/bin/env bash
# Starts the development stack with Docker Compose (Phase 5.1, 5.8).
#   deploy/scripts/dev_up.sh            build and start, wait until healthy
#   deploy/scripts/dev_up.sh down       stop (keeps the database volume)
#   deploy/scripts/dev_up.sh reset      stop and delete the dev database volume
#   ARENA_DOMAIN=dev-api.example.org deploy/scripts/dev_up.sh devvps [down|reset]
#                                       the same on a separate development VPS:
#                                       HTTPS via Caddy, Nakama API not published
#                                       (docker-compose.devvps.yml, deploy/devvps.md)
#   deploy/scripts/dev_up.sh devip [down|reset]
#                                       development server by IP over plain HTTP:
#                                       API on ARENA_HTTP_PORT (default 80), console
#                                       on 127.0.0.1, PostgreSQL internal
#                                       (docker-compose.devip.yml, deploy/devip.md)
# On the first run deploy/dev.env is created from dev.env.example, with each
# empty *_KEY, *_PASSWORD and *_SECRET value replaced by a random one.
# Development only, never production.
# Extra build CA (TLS-intercepting proxy): ARENA_BUILD_CA=/path/to/ca.pem
set -euo pipefail
DEPLOY="$(cd "$(dirname "$0")/.." && pwd)"
cd "$DEPLOY"
ENV_FILE="$DEPLOY/dev.env"
COMPOSE=(docker compose -f "$DEPLOY/docker-compose.yml")
if [ "${1:-}" = "devvps" ]; then
	shift
	: "${ARENA_DOMAIN:?set ARENA_DOMAIN to the dev VPS host name}"
	COMPOSE+=(-f "$DEPLOY/docker-compose.devvps.yml")
elif [ "${1:-}" = "devip" ]; then
	shift
	COMPOSE+=(-f "$DEPLOY/docker-compose.devip.yml")
fi

case "${1:-up}" in
down) exec "${COMPOSE[@]}" down ;;
reset) exec "${COMPOSE[@]}" down --volumes ;;
up) ;;
*) echo "usage: dev_up.sh [devvps|devip] [up|down|reset]" >&2; exit 2 ;;
esac

if [ ! -f "$ENV_FILE" ]; then
	umask 077
	while IFS= read -r line; do
		if [[ "$line" =~ ^[A-Z_]+_(KEY|PASSWORD|SECRET)=$ ]]; then
			line="${line}$(openssl rand -hex 24)"
		fi
		printf '%s\n' "$line"
	done < "$DEPLOY/dev.env.example" > "$ENV_FILE"
	echo "dev_up: created $ENV_FILE with random development secrets"
fi

if [ -n "${ARENA_BUILD_CA:-}" ]; then
	# Build outside compose so the CA can be passed as a build secret.
	docker build --network host ${HTTPS_PROXY:+--build-arg HTTPS_PROXY="$HTTPS_PROXY"} \
		--secret id=ca,src="$ARENA_BUILD_CA" -f "$DEPLOY/nakama.Dockerfile" -t pacman-arena/nakama:dev "$DEPLOY/.."
	"${COMPOSE[@]}" up -d --wait --no-build
else
	"${COMPOSE[@]}" up -d --wait --build
fi
"${COMPOSE[@]}" ps
