# Pacman Arena — Backend

> Codename. See the game repo for the full design set.

Nakama (Go runtime module `arena`), PostgreSQL migrations (schema `arena`) and Linux VPS deployment.
Game & Arena Server: [pacman-client](https://github.com/vakiliali79/pacman-client).

**Status: Phase 0 complete — orchestration prototype (fleet registry, signed match tickets, matchmaker hook) and the first migration. Nothing is deployed to any VPS.** Report: [pacman-client/docs/phase0-report.md](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/docs/phase0-report.md).

## Running

```sh
cd nakama && go vet ./... && go test ./...                     # unit tests (fleet, tickets, match config)
go build -buildmode=plugin -trimpath -o ../build/arena.so .     # must match the Nakama server's Go toolchain
deploy/scripts/local_stack.sh                                   # local Postgres + Nakama for development only
```

Secrets: copy `config/nakama.secrets.env.example`; `ARENA_TICKET_SECRET` is required.


## Design documents

* [04 — Database schema](docs/04-database-schema.md)
* [10 — Deployment architecture](docs/10-deployment-architecture.md)
* All others (architecture, multiplayer, level generation, AI, roadmap, testing): [pacman-client/docs](https://github.com/vakiliali79/pacman-client/blob/ccr-164bdcad-2r3scs/README.md)
