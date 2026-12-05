# Development server by IP over HTTP (Phase 5, D5)

The Phase 5 phone test runs against the existing VPS **193.5.44.49**, reached as
**`http://193.5.44.49`**. No domain and no TLS, so this is **development only**:
session tokens cross the internet unencrypted. Production stays HTTPS-only
(Phase 10, a different machine and compose file).

Only the separate Android build **"Android Dev HTTP"** (package
`dev.codename.pacmanarena.proto.devhttp`) may use plain HTTP, and only to this
IP. Its network security config allows cleartext only for `193.5.44.49`. The
normal "Android" build has no such config (target SDK 36, cleartext refused).

## What is exposed

| Port | Service | Reachable from |
|------|---------|----------------|
| `${ARENA_HTTP_PORT:-80}`/tcp | Nakama API (HTTP + WebSocket) | internet (the phone) |
| 7351 | Nakama console | `127.0.0.1` on the VPS only (SSH tunnel) |
| 7349 | Nakama gRPC | not published |
| 5432 | PostgreSQL | not published (Docker network only) |

Docker publishes ports past ufw/iptables INPUT rules, so the compose files
publish nothing else; nothing must be added to `ports:` on this machine.

Every name carries the `pacman-arena-dev` compose project prefix: its own
containers, network and volume (`pacman-arena-dev_pgdata`). Nothing of an
existing application is reused, stopped or changed. Limits: Nakama 768 MB /
1 CPU, PostgreSQL 512 MB / 1 CPU (`shared_buffers=128MB`, 50 connections).

Checked in the build container: from the outward address only port 80
answered (7349, 7350, 7351, 5432 closed); the 12 Go integration tests and the
Godot client check (13 steps, URL without a port) passed over port 80;
memory use at idle was about 40 MB (PostgreSQL) and 20 MB (Nakama).

## Step 1: read-only inspection (before anything is installed)

Copy the script to the VPS and run it. It changes nothing.

```sh
scp deploy/scripts/vps_inspect.sh <user>@193.5.44.49:~/
ssh <user>@193.5.44.49 'sudo bash ~/vps_inspect.sh 2>&1 | tee ~/arena_inspect.txt'
```

Send back `~/arena_inspect.txt`. The deployment waits for that review. What
decides the plan:

* **Port 80 in use** (nginx, Apache, Caddy, another container): do not take
  it. Use `ARENA_HTTP_PORT=7350` (or another free port) and in the app
  Settings → Online server → Custom URL `http://193.5.44.49:7350`. The
  dev build allows HTTP to any port on this IP; no rebuild needed. Routing
  through the existing web server would change it, so only with your approval.
* **Free RAM** below about 1.3 GB plus what the existing applications need:
  lower the limits in `docker-compose.devip.yml` first.
* **Docker missing**: installing Docker Engine and the compose plugin changes
  the server (packages, iptables chains, a daemon) and needs your go-ahead.
* **Firewall**: if a provider or ufw firewall blocks the chosen port, opening
  it is a change you make or approve; this kit does not touch firewall rules.
* **Disk**: the build needs about 3 GB (Go toolchain image, Nakama image).

## Step 2: deploy (only after your confirmation)

On the VPS, as a user that may run docker:

```sh
git clone https://github.com/vakiliali79/pacman-backend ~/pacman-backend
cd ~/pacman-backend
git checkout ccr-164bdcad-2r3scs
deploy/scripts/dev_up.sh devip
# port 80 taken:  ARENA_HTTP_PORT=7350 deploy/scripts/dev_up.sh devip
```

The first run builds the Nakama image on the VPS (Go module download), writes
`deploy/dev.env` with random secrets (mode 0600; never commit it), starts
PostgreSQL, runs the migrations and waits until Nakama is healthy.

## Step 3: checks

From your computer:

```sh
curl -s -o /dev/null -w "%{http_code}\n" http://193.5.44.49/healthcheck     # 200
for p in 7349 7350 7351 5432; do nc -z -w 3 193.5.44.49 $p && echo "$p OPEN (wrong)" || echo "$p closed"; done
ARENA_API=http://193.5.44.49 deploy/scripts/integration_test.sh   # optional, from a checkout with Go
```

On the VPS: `docker compose -p pacman-arena-dev ps` and `docker stats --no-stream`.

Console (admin), through an SSH tunnel only:

```sh
ssh -L 7351:127.0.0.1:7351 <user>@193.5.44.49    # then open http://127.0.0.1:7351
grep NAKAMA_CONSOLE_PASSWORD ~/pacman-backend/deploy/dev.env   # on the VPS
```

## Step 4: the phone

1. Install `build/android/pacman-arena-0.5.0-dev-http.apk` from the client
   repository build (`adb install -r …` or copy it to the phone). It installs
   beside the normal build ("Pacman Arena DEV (HTTP)").
2. Open it → Online. It defaults to `http://193.5.44.49`; Settings shows the
   URL under Custom.
3. Expected: the Online screen shows the player and the profile; change the
   display name, close and reopen the app: same account, new name.
4. Mobile data and Wi-Fi both count; a captive portal or a carrier proxy can
   block plain HTTP on port 80.

Phase 5 closes when this works on the phone.

## Stop, reset, remove

```sh
deploy/scripts/dev_up.sh devip down     # stop, keep the dev database
deploy/scripts/dev_up.sh devip reset    # stop and delete the dev database volume
docker image rm pacman-arena/nakama:dev # remove the image too
```

Only `pacman-arena-dev` containers, network and volume are affected.

## Risks (development only)

* Plain HTTP: tokens and profile data can be read on the path. Use a test
  account only; no real Google sign-in on this server.
* The API port is public with no rate limits; brute force or noise is
  possible. Stop the stack when not testing.
* Ports published by Docker bypass ufw INPUT rules; only the API port is
  published.
* Building on the VPS costs CPU and RAM for a few minutes; existing
  applications may slow during the build.
