# Development VPS (Phase 5.8, decision D5)

A **separate development server** so a real Android phone can reach the
backend. It is not production: no player data that matters, its own secrets,
its own host name. Production (Phase 10) is a different machine and a
different compose file.

## What is exposed

| Port | Service | Reachable from |
|------|---------|----------------|
| 443/tcp | Caddy → Nakama API (HTTPS + WebSocket), Let's Encrypt certificate | internet (the phone) |
| 80/tcp | Caddy: ACME challenge and redirect to HTTPS | internet |
| 22/tcp | SSH | your IP, ideally |
| 7351 | Nakama console | `127.0.0.1` on the VPS only (SSH tunnel) |
| 7350 | Nakama API, plain HTTP | not published (only through Caddy) |
| 5432 | PostgreSQL | not published (Docker network only) |

Checked in the build container with `ARENA_DOMAIN=localhost` (Caddy's local CA instead of Let's Encrypt):
* from the machine's outward address, only 80 and 443 answered; 7350, 7351 and 5432 were closed;
* the Go integration tests (12) and the Godot client check (13 steps) passed over HTTPS through Caddy;
* HTTP redirected to HTTPS (308), and HSTS was set.

## Set-up (your steps)

1. **A small VPS** (1 vCPU / 1–2 GB is enough for Phase 5) with Docker Engine and the compose plugin. Use a DNS name that points at it, for example `dev-api.example.org`.
2. **Firewall.** Allow only 22, 80 and 443:
   ```sh
   ufw default deny incoming && ufw allow 22/tcp && ufw allow 80/tcp && ufw allow 443/tcp && ufw enable
   ```
   Docker publishes ports past ufw. That is why the compose files bind only Caddy to public ports and keep everything else unpublished or on 127.0.0.1. Do not add `ports:` to `postgres` or `nakama` on this machine.
3. **Get the code:** clone `pacman-backend` and check out the branch.
4. **Start it:**
   ```sh
   ARENA_DOMAIN=dev-api.example.org deploy/scripts/dev_up.sh devvps
   ```
   The first run writes `deploy/dev.env` with random secrets (mode 0600). Keep it on the VPS; never commit it.
5. **Check it from your computer:**
   ```sh
   curl -s -o /dev/null -w "%{http_code}\n" https://dev-api.example.org/healthcheck
   ```
   This should print 200. Then check that the other ports are closed:
   ```sh
   nc -zv dev-api.example.org 7350
   nc -zv dev-api.example.org 7351
   nc -zv dev-api.example.org 5432
   ```
   All three must fail.
6. **Console, when needed:**
   ```sh
   ssh -L 7351:127.0.0.1:7351 user@vps
   ```
   Then open http://127.0.0.1:7351; the credentials are in `deploy/dev.env`.
7. **Stop it:** `ARENA_DOMAIN=... deploy/scripts/dev_up.sh devvps down`. Use `reset` to also delete the dev database.

## Phone check (APK 0.5.0)

On a debug build: Settings → Online server → Custom URL → `https://dev-api.example.org`. Press Enter. Then go back to the main menu.

| # | Step | Expected |
|---|------|----------|
| 1 | Main menu after a few seconds | Status line "Online" |
| 2 | Online profile | Level 1, 0 XP, an account name; Google button disabled ("not available yet") |
| 3 | Save a display name, e.g. "ab" | Refused at once: "3 to 20 characters" |
| 4 | Save a valid name | "Saved"; the main menu shows "Online as <name>" |
| 5 | Close the app fully, reopen | "Online as <name>" again, with no new account (same account name on the profile) |
| 6 | Airplane mode, open Online profile | "server unavailable" with Retry; Classic and Arena still play |
| 7 | Airplane mode off, Retry | Online again |
| 8 | Leave the app in the background for more than 2 hours (the session lifetime), reopen, open the profile | Still online, the profile loads: the session was refreshed |
| 9 | Play one Classic and one Arena match | Unchanged from 0.4.1 |

Plain `http://` addresses do not work on Android (cleartext traffic is off), so the dev VPS must use HTTPS.
