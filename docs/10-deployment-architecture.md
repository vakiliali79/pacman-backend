# 10 — Deployment Architecture (Linux VPS)

Status: **Updated after Phase 0** — capacity figures are measured (see §7); nothing is deployed to the VPS yet.

## 1. Target

Single Linux VPS for launch (Ubuntu LTS / Debian stable), **4 vCPU / 8 GB RAM / 80 GB SSD** as the starting size, everything in Docker Compose. Designed so that Arena Servers can move to extra hosts without changing anything else.

## 2. Topology

```
Internet
  │ 443/tcp (HTTPS + WSS)            7777-7780/udp (ENet gameplay)
  ▼                                   ▼
┌──────────────────────────── VPS (ufw: allow 22, 443, 7777-7780/udp) ─────────────────┐
│  ┌────────┐  http   ┌──────────────────────┐   sql   ┌──────────────┐                 │
│  │ Caddy  │────────▶│ nakama  :7350 (api)  │────────▶│ postgres     │ (no host port)  │
│  │ TLS,   │         │         :7351 console│         │ volume: pgdata│                │
│  │ HSTS   │         │         :9100 metrics│         └──────────────┘                 │
│  └────────┘         └─────────▲────────────┘                                          │
│     console 7351 bound to 127.0.0.1 only (SSH tunnel)                                 │
│                               │ private docker network "backend" (http_key + HMAC)    │
│                    ┌──────────┴──────────────────────────────────┐                    │
│                    │ arena-server ×4 (one per vCPU, ports 7777-80)│ host UDP ports     │
│                    │ headless Godot export, stateless             │                    │
│                    └─────────────────────────────────────────────┘                    │
│  optional profile "monitoring": prometheus + grafana (127.0.0.1 only) + node-exporter │
│  backup timer (systemd) → pg_dump → encrypted → off-site object storage               │
└───────────────────────────────────────────────────────────────────────────────────────┘
```

## 3. Containers (`deploy/docker-compose.yml`)

| Service | Image | Notes |
|---------|-------|-------|
| `postgres` | `postgres:<pinned major>` | Volume `pgdata`; tuned `shared_buffers`≈1 GB, `max_connections` small; healthcheck `pg_isready`. |
| `nakama-migrate` | the `nakama` image, one-shot | `nakama migrate up` (Nakama's own tables). Runs first because `arena` tables reference `public.users`. |
| `migrate` | `postgres` (psql one-shot) | `deploy/scripts/migrate.sh`: applies `migrations/*.up.sql` for schema `arena`, one transaction per file, version in `arena.schema_migration`; `nakama` depends on it completing. |
| `nakama` | built from `deploy/nakama.Dockerfile`: stage 1 `heroiclabs/nakama-pluginbuilder:3.42.0` builds `arena.so`; stage 2 `heroiclabs/nakama:3.42.0` (plugin and server must share the exact Go toolchain — Phase 0 verified 3.42.0 + Go 1.27.3) | Starts with `config/nakama.yml`; secrets via env file. |
| `arena-server` | built in `pacman-client` CI: `debian-slim` + exported headless Godot binary + `.pck` | Started and restarted by Compose/systemd (Nakama never starts processes; they self-register by heartbeat); explicit UDP port per replica; env: `ARENA_PORT`, `ARENA_REGION`, `NAKAMA_URL=http://nakama:7350`, `NAKAMA_HTTP_KEY`, `TICKET_SECRET`, `MAX_MATCHES`; `restart: unless-stopped`; memory limit per replica. |
| `verifier` | `deploy/verifier.Dockerfile` (Phase 7): `debian:bookworm-slim` + Godot 4.7.2 (official zip, SHA-256 pinned) + the client's `src`, `assets`, `scenes`, `addons` from a client checkout (build context `client`) | Headless `src/server/verify_main.gd`: claims pending single-player runs over the server key, re-simulates, posts verdicts. No port. `deploy/docker-compose.verifier.yml` (dev stacks); several replicas are safe (`FOR UPDATE SKIP LOCKED`). Must be rebuilt when `SIM_VERSION` changes. |
| `caddy` | `caddy:<pinned>` | Automatic Let's Encrypt; reverse-proxies `api.<domain>` → `nakama:7350` (gRPC-gateway HTTP + WebSocket). |
| `prometheus`, `grafana` | optional profile | Scrape Nakama metrics, node exporter, Arena Server metrics (exposed via Nakama heartbeat or a tiny text endpoint later). |

All images pinned by version (and digest in production). No Postgres or Nakama console port is exposed publicly.

## 4. Secrets & configuration

| Secret | Used by | Stored |
|--------|---------|--------|
| Postgres password | postgres, nakama, migrate | `/etc/pacman-arena/secrets.env` (root-only, 0600), injected via `env_file` |
| Nakama `session.encryption_key`, `refresh_encryption_key`, `runtime.http_key`, console credentials | nakama | same |
| `socket.server_key` | nakama + client (public by design) | config |
| `TICKET_SECRET` (HMAC, with key id for rotation) | nakama Go module + arena-server | same |
| Backup encryption key | backup script | same (and offline copy) |

No secret is committed; `config/nakama.secrets.env.example` documents the names.

## 5. Build & release pipeline

```
pacman-client (GitHub Actions)                     pacman-backend (GitHub Actions)
  tests ─▶ export Android AAB (signed, Play)          go test ─▶ pluginbuilder ─▶ nakama image
       └─▶ export Linux dedicated server ─▶ arena-server image      └─▶ migration tests
                     │ push to GHCR (private)                        │ push to GHCR
                     └─────────────────────┬─────────────────────────┘
                                           ▼
                deploy.sh on VPS (manual approval / tag): pull pinned tags → migrate → rolling update
```

* Image tags = git SHA + semver; `.env` on the server pins the exact tags.
* `deploy.sh`:
  1. `docker compose pull`
  2. backup snapshot (`pg_dump`)
  3. run `migrate` (backward-compatible migrations only: expand → deploy → contract)
  4. restart `nakama` (brief API blip; clients retry) — matches in progress are unaffected because they live on Arena Servers
  5. **rolling Arena Server update:** start new replicas on spare ports, mark old ones `draining` via RPC, old ones exit when their matches end (max 10 min), then swap ports.
* Client compatibility: Nakama remote config holds `min_client_version` and per-`sim_version` server pools; old clients get "update required".

## 6. Operations

* **Health checks:** compose healthchecks; `healthcheck.sh` (cron, 1 min) hits Nakama `/healthcheck` and checks fleet heartbeats; alerts via email/Telegram webhook.
* **Logs:** Docker `json-file` with rotation (`max-size 50m, max-file 5`); Nakama JSON logs; Arena Server JSON logs.
* **Metrics & alerts:** Nakama API latency, active sessions, matchmaker queue time; Arena tick p99, matches, dropped packets; Postgres connections, disk; host CPU/RAM/disk. Alert on: tick p99 > 3 ms, no heartbeat 30 s, disk > 80 %, failed backup.
* **Backups:** nightly `pg_dump -Fc` → `age`/`gpg` encryption → off-site object storage (S3-compatible), 7 daily + 4 weekly + 6 monthly; replay files synced likewise. **Monthly restore drill** into a scratch container with a row-count/consistency check.
* **Hardening:** SSH keys only, no root login, `ufw` default deny, `fail2ban` for SSH, unattended security upgrades, Docker daemon not exposed, containers run as non-root, read-only root FS where possible, resource limits on every container.
* **Abuse:** Caddy rate limit on auth endpoints; Nakama per-user RPC rate limits in hooks; UDP flood mitigation via provider firewall + per-IP connection limits in Arena Server.

## 7. Capacity planning (measured in Phase 0 — not yet on the target VPS)

Measured on a 4-vCPU Xeon @ 2.1 GHz build host (pacman-client `docs/phase0-report.md` §5):

| Quantity | Measured | Notes |
|---|---|---|
| Arena Server RSS | ~101 MB per process, flat from 0 to 64 matches | engine baseline dominates; ~49 KB engine heap per match |
| CPU per 8-player match | ~0.7 % of one core (incl. ENet I/O); idle process 1.3 % | slope from 1 → 32 matches |
| Verified concurrent matches | **32 matches / 256 players per process** with healthy client metrics | 64 inconclusive (load generator saturated the same host) |
| Bandwidth | ~0.3 Mbit/s per 8-player match (server egress incl. IP/UDP headers) | ENet, 30 Hz snapshots |
| Nakama relay (if the socket were used for gameplay) | +5 % of a core per match | reason the socket is meta-only |

**No capacity beyond these figures is claimed.** The Phase 6 load test on the chosen VPS type, with a separate load-generator machine, sets the production values for `capacity_slots`, processes per vCPU, and the VPS size. Until then, a provisional plan for a 4-vCPU VPS is 2 Arena Server processes × 32 matches = 512 players in matches, with the rest of the CPU left to Nakama and PostgreSQL.

## 8. Scale-out path (no redesign needed)

1. Bigger VPS / more Arena Server replicas.
2. Additional **Arena-only** VPS hosts in other regions (register via heartbeat with `region`; matchmaker property `region`).
3. Move Postgres to a managed instance; Nakama to its own host.
4. Nakama cluster (enterprise) or multiple Nakama nodes behind a load balancer only if needed — fleet allocation already uses DB row locks, so it remains correct with several nodes.

## 9. Environments

| Env | Where | Purpose |
|-----|-------|---------|
| `local` | developer machine, `deploy/scripts/dev_up.sh` (compose) | development; Arena Server can run from the Godot editor |
| `devvps` | separate small VPS, `dev_up.sh devvps` (`deploy/devvps.md`, Phase 5.8) | real-phone testing against the backend: only Caddy (80/443, Let's Encrypt) public; Nakama API unpublished, console on 127.0.0.1, PostgreSQL internal; never production |
| `devip` | existing VPS 193.5.44.49 by IP, `dev_up.sh devip` (`deploy/devip.md`) | real-phone testing without a domain: Nakama API on plain HTTP port 80 (or `ARENA_HTTP_PORT`) for the "Android Dev HTTP" build only, console on 127.0.0.1, PostgreSQL internal, memory/CPU limits; `vps_inspect.sh` (read-only) runs first; never production |
| `staging` | small VPS (or same VPS, separate compose project + ports) | release candidates, load tests, beta |
| `production` | VPS | players |
