#!/usr/bin/env bash
# Builds pacman-arena/verifier:dev from a client checkout (Phase 7).
#   deploy/scripts/verifier_build.sh [path/to/pacman-client]
# Extra build CA (TLS-intercepting proxy): ARENA_BUILD_CA=/path/to/ca.pem
set -euo pipefail
DEPLOY="$(cd "$(dirname "$0")/.." && pwd)"
CLIENT="$(cd "${1:-$DEPLOY/../../pacman-client}" && pwd)"
if [ ! -f "$CLIENT/src/server/verify_main.gd" ]; then
	echo "verifier_build: $CLIENT is not a client checkout" >&2
	exit 2
fi
args=(--build-context "client=$CLIENT" -f "$DEPLOY/verifier.Dockerfile" -t pacman-arena/verifier:dev)
if [ -n "${ARENA_BUILD_CA:-}" ]; then
	args+=(--secret "id=ca,src=$ARENA_BUILD_CA")
fi
if [ -n "${HTTPS_PROXY:-}" ]; then
	args+=(--network host --build-arg "HTTPS_PROXY=$HTTPS_PROXY")
fi
docker build "${args[@]}" "$DEPLOY"
echo "verifier_build: built from client $(git -C "$CLIENT" rev-parse --short HEAD 2>/dev/null || echo unknown)"
