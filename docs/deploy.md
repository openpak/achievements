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
| `ACHIEVEMENTS_CORE_ADDRESS`, `ACHIEVEMENTS_CORE_INTERNAL_KEY` | the account core gRPC and the key presented there (unlocks are always announced; needs account core v0.19.2 or later) |
| `ACHIEVEMENTS_INTERNAL_KEY` | at least 32 bytes; what adapters (gRPC `x-internal-key`), the erasure finaliser (`X-Internal-Key`) and the PS3 trophy read (`Bearer`) present |
| `REWARDS_EVENTS_URL`, `REWARDS_EVENTS_KEY[_FILE]` | optional rewards events; off while unset |
| `REWARDS_EMIT_DATABASE_URL` | PostgreSQL DSN for the durable event queue. Use the private database service address in a container. |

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

## Rewards delivery check

If the shared environment points to the host loopback address, put
`REWARDS_EMIT_DATABASE_URL` with the private database hostname in a second
protected environment file. Load it after the shared file. Confirm the
startup message reports a durable queue in Postgres. A connection refusal
means queued events can be lost on restart. Restore connectivity and check
the outbox before replacing a process.

## Process termination

Send `SIGTERM` or `SIGINT` and allow at least ten seconds before forcing a stop.
Allow active requests up to six seconds to finish. Long-lived connections can close at the deadline.
Check the service logs before retrying interrupted writes.
