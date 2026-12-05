# Pacman Arena — Backend

> Codename. See the game repo for the full design set.

Nakama (Go runtime module `arena`), PostgreSQL migrations (schema `arena`) and Linux VPS deployment.
Game & Arena Server: [pacman-client](https://github.com/vakiliali79/pacman-client).

**Status: Phase 7 (accounts, progression, social; branch `phase7-accounts-progression-social`): migration 0003 (`player_stats`, `replay`, `single_player_run`, `achievement` seeded with 8, `player_achievement`, `audit_event`, `account_transfer`), `internal/progression` (XP, levels, daily cap, achievements), `internal/runs` (run queue, verdicts in one transaction), `internal/account` (transfer codes), 13 new RPCs, remote-config switches `progression`, `friends`, `account_transfer`, and a verifier container for the development stacks (`deploy/verifier.Dockerfile`); nothing deployed; report: `pacman-client/docs/phase7-report.md`. Earlier: Phase 2 (playable offline game) is built; 60 FPS verified on the test phone (Xiaomi 2312DRA50G, 59.7 / 59.9 FPS); stabilisation pass done (NPC navigation fixes, Performance test without OS-level touch injection, client build 0.2.2-phase2); battery and stability checks pending; Phase 3 (Arena `large_timed`): backend sync done in subphase 3.6 (design §4.6) — `CurrentSimVersion` 3, `ModeArenaTimed` 2, `matchcfg.Parse`/`Validate` apply the client's version and mode rules (v2: modes 0–1; v3: modes 0–2; unknown modes and (v2, mode 2) rejected), v3 interop fixtures for mode 1 and mode 2 (the v2 fixtures are kept), fleet test that a v2 server never gets a v3 match; the matchmaker still creates Small Arena (mode 1) tickets until online `large_timed` (Phase 6); Phase 4 (subphase 4.6): `CurrentSimVersion` 4 (ghost AI tiers in the Arena modes; the tier travels in the client's ruleset, not in the 13 config bytes; version 4 has the modes of version 3), v4 interop fixtures (the v2 and v3 ones are kept as `*_v2*`/`*_v3*`), fleet test that a v3 server never gets a v4 match; Phase 4 closed (client build 0.4.1; the device run was a manual play-test, FPS, frame pacing, memory and temperature not independently reviewed); Phase 5 (backend foundation): implementation complete (compose stack, `arena` migrations 0001–0002 with an up/down test, account hooks, profile RPCs, remote config and minimum client version 0.5.0, development VPS kit in `deploy/devvps.md`); open for the real-phone run against a development VPS (`pacman-client/docs/phase5-report.md`); nothing is deployed; offline replays use level sets and difficulty presets, and leaderboard verification will accept only the default (Normal) ruleset (see `docs/04-database-schema.md` §5). Phase 1 complete on the backend side — tickets and fleet carry simulation version 2 (`matchcfg.CurrentSimVersion`, must equal the client's `SimVersion.SIM_VERSION`); interop fixtures regenerated. Phase 0 delivered the orchestration prototype (fleet registry, signed match tickets, matchmaker hook) and the first migration. Nothing is deployed to any VPS. GitHub Actions is blocked by an account billing lock; tests run locally.** Reports: [Phase 0](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/docs/phase0-report.md), [Phase 1](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/docs/phase1-report.md), [Phase 2](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/docs/phase2-report.md), [Phase 2 device checklist](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/docs/phase2-device-checklist.md), [battery and stability](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/docs/phase2-battery-stability.md).

## Running

```sh
cd nakama && go vet ./... && go test ./...                     # unit tests (auth, fleet, tickets, match config)
go build -buildmode=plugin -trimpath -o ../build/arena.so .     # must match the Nakama server's Go toolchain
```

### Local development stack (Docker Compose, Phase 5.1)

```sh
deploy/scripts/dev_up.sh          # build Nakama + arena plugin, start postgres -> migrations -> nakama, wait until healthy
deploy/scripts/dev_up.sh down     # stop (the database volume is kept)
deploy/scripts/dev_up.sh reset    # stop and delete the dev database
```

* The first run creates `deploy/dev.env` (git-ignored) from `deploy/dev.env.example` with random secrets.
* Nakama API on `127.0.0.1:7350`, console on `127.0.0.1:7351`. PostgreSQL has no host port. To reach the API from a phone on the same LAN: `ARENA_BIND=0.0.0.0 deploy/scripts/dev_up.sh` (development only).
* Behind a TLS-intercepting proxy, pass the CA for the plugin build: `ARENA_BUILD_CA=/path/to/ca.pem deploy/scripts/dev_up.sh`.
* Migration test (throwaway database, also the CI job): `deploy/scripts/migration_test.sh`.
* Integration tests against the running stack (also a CI job): `deploy/scripts/integration_test.sh` (Go tests tagged `integration` in `nakama/integration/`, plus database checks).
* Migrations by hand: `docker compose -f deploy/docker-compose.yml run --rm migrate` (up), or run `deploy/scripts/migrate.sh /migrations down|status` in that container.

Development VPS for real-phone tests (HTTPS via Caddy, only 80/443 public): `ARENA_DOMAIN=dev-api.example.org deploy/scripts/dev_up.sh devvps`, see [`deploy/devvps.md`](deploy/devvps.md). Without a domain, by IP over plain HTTP for the development Android build only (API on port 80, console on 127.0.0.1, PostgreSQL internal): `deploy/scripts/dev_up.sh devip`, after the read-only `deploy/scripts/vps_inspect.sh`, see [`deploy/devip.md`](deploy/devip.md).

Run verifier (Phase 7): headless Godot running the client's `src/server/verify_main.gd`; it claims pending runs, re-simulates them and posts the verdict. `deploy/scripts/verifier_build.sh ../pacman-client` builds `pacman-arena/verifier:dev` (Godot 4.7.2 pinned by SHA-256, client checkout as a build context); add it to a stack with `-f deploy/docker-compose.verifier.yml up -d verifier`. The client commit must have the clients' `SIM_VERSION`. Without it, runs stay `pending` and the client shows them as waiting.

Fallback without Docker: `NAKAMA_BIN=/path/to/nakama deploy/scripts/local_stack.sh` (local PostgreSQL + Nakama 3.42.0 built with Go 1.27.3). Secrets for a server: copy `config/nakama.secrets.env.example`; `ARENA_TICKET_SECRET` is required.


## Client RPCs (user session)

| RPC | Payload | Returns |
|-----|---------|---------|
| `profile_get` | `{}` | profile: `user_id, username, display_name, account_level, xp, equipped_skin, equipped_trail, unlocked_cosmetics, country, settings, created_at, updated_at` |
| `profile_update` | any of `display_name, equipped_skin, equipped_trail, country` (ISO alpha-2, `""` clears), `settings` (object ≤ 2 KB, ≤ 32 keys, replaces) | the updated profile; unknown or server-owned fields are refused (code 3) |
| `arena_get_active_match` | `{}` | `{"active": false}` or the match and a fresh ticket |
| `config_get` | `{}` | `config/remote_config.json` (min/latest client version, update URL, feature switches, message) + `sim_version` + `server_time` |

| `run_submit` | `{run_id (UUID), mode (classic, arena, large_arena), sim_version, bot_skill (-1..3), claimed_score, replay (base64, ≤ 256 KB)}` | `{run_id, status}`; idempotent by `run_id`; a replay already submitted by anyone is refused (code 6 `duplicate_replay`); ≤ 30 per hour (code 8), ≤ 100 pending |
| `run_status` | `{run_ids: [...]}` (≤ 50) | `{runs: [{run_id, status, reason?, xp_awarded, unlocked?, verified_score?, mode}]}`; unknown ids give `unknown` |
| `progress_get` | `{}` | `{account_level, xp, level_xp, next_level_xp, xp_today, daily_cap, stats: {mode: {...}}, achievements: [...], pending_runs, min_run_seconds}` |
| `account_transfer_create` | `{}` | `{code: "XXXXX-XXXXX", expires_at, ttl_s: 600}`; ≤ 10 per hour |
| `account_transfer_claim` | `{code}` | links the caller's device to the code's account; the caller's account must be empty (one device, no progress, no friends) and is deleted (`account_not_empty`, `same_account`, `too_many_devices`, `invalid_code`, `rate_limited`) |
| `account_delete` | `{confirm: "DELETE"}` | deletes the account; every `arena` row goes with it (cascade) |
| `friend_list` | `{}` | friends with state `friend`, `sent`, `received`, `blocked`; level only for mutual friends |
| `friend_add` | `{username}` | invite, or accept a received invite; ≤ 100 |
| `friend_remove`, `friend_block` | `{user_id}` | |
| `friend_profile` | `{user_id}` | display name, level, per-mode stats; mutual friends only (else code 5) |

Sign-in (device, Google) and session refresh need session var `client_version` ≥ `min_client_version` (else code 9 `client_update_required`). The remote config is a static file read at start (a change needs a restart); an invalid or missing file stops Nakama from starting.

Account rules (display names, fixed usernames, Google audience): `nakama/internal/auth`. Server-only RPCs (http_key): `arena_server_heartbeat`, `arena_match_ended`, `arena_fleet_status`, and for the run verifier `run_claim` and `run_verdict` (a user session is refused with code 7).

## Design documents

* [04 — Database schema](docs/04-database-schema.md)
* [10 — Deployment architecture](docs/10-deployment-architecture.md)
* All others (architecture, multiplayer, level generation, AI, roadmap, testing): [pacman-client/docs](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/README.md)
