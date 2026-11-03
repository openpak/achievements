# Deploy

## Run

```sh
cp example.env .env   # fill in required values
set -a; . ./.env; set +a
GOWORK=off go run ./cmd/achievements
```

## Environment

| Variable | Meaning |
| --- | --- |
| `ACHIEVEMENTS_DATABASE_URL` | Postgres database `achievements`; the schema migrates at start |
| `ACHIEVEMENTS_HTTP_ADDR` / `_GRPC_ADDR` / `_METRICS_ADDR` | `:20220` / `:20221` / `:20222` |
| `ACHIEVEMENTS_ANNOUNCE` | `1` announces unlocks on the account core stream; off by default because the core must admit `achievement.unlocked` first |
| `ACHIEVEMENTS_CORE_ADDRESS`, `ACHIEVEMENTS_CORE_INTERNAL_KEY` | the account core gRPC and the key presented there (only with `ACHIEVEMENTS_ANNOUNCE=1`) |
| `ACHIEVEMENTS_INTERNAL_KEY` | at least 32 bytes; what adapters (gRPC `x-internal-key`), the erasure finaliser (`X-Internal-Key`) and the PS3 trophy read (`Bearer`) present |
| `REWARDS_EVENTS_URL`, `REWARDS_EVENTS_KEY[_FILE]` | optional rewards events; off while unset |

## Production (rootless Podman)

1. Create the role and database: `podman exec openpak-postgres psql -U postgres -c "CREATE ROLE achievements LOGIN PASSWORD '…'" -c 'CREATE DATABASE achievements OWNER achievements'`.
2. Add the `ACHIEVEMENTS_*` lines to the shared `~/openpak/deploy/.env`.
3. Copy `deploy/openpak-achievements.container` to `~/.config/containers/systemd/`, run
   `~/openpak/deploy/pin-ips.sh --apply`, `systemctl --user daemon-reload`, then
   `systemctl --user start openpak-achievements`.
4. Check inside the network: `podman exec openpak-chat wget -qO- http://openpak-achievements:20220/healthz`
   (HTTP 200, empty body).

The HTTP port is on the container network and loopback only; never route it through Traefik.
Image `ghcr.io/openpak/achievements`, built by the tag-only release workflow.
