# Achievements

OpenPak's neutral achievements service.

| | |
| --- | --- |
| Network | Core (all consoles) |
| Role | Trophies and achievements for every network: the catalogue consoles upload, each account's unlocks and progress, totals per title and DLC group, one title history across consoles |
| Depends on | PostgreSQL; optionally [`account`](https://github.com/openpak/account) (event stream) |
| Used by | [`np-trophy`](https://github.com/openpak/np-trophy) (PS3), [`ps5-trophy`](https://github.com/openpak/ps5-trophy) (PS5), [`x360-xstats`](https://github.com/openpak/x360-xstats) (Xbox 360 catalogue), [`xbl`](https://github.com/openpak/xbl) (Xbox Live), [`demonware`](https://github.com/openpak/demonware) (CTR), [`astroneer`](https://github.com/openpak/astroneer), the website and Companion |
| Image | `ghcr.io/openpak/achievements` |
| Ports | 20220 HTTP, 20221 gRPC, 20222 metrics (block 20220) |
| Licence | AGPL-3.0-only |

## Model

* **Title key**: one neutral key per game across networks. `title_keys` maps
  `(network, native id)` to it (a PS3/PS4/PS5 `NPWR04270_00`, an Xbox 360 title id, a Switch
  application id). An unmapped native id registers itself as `<network>:<native>` so nothing is
  lost. Map several native ids to one key only when they share one achievement set.
* **Catalogue** `(title, achievement id)`: group (`default` or a DLC group), kind, name,
  description, grade, points, hidden, image ref, progress target. Stored only as a console
  uploaded it; the service never invents a name, and unlocks work without one.
* **Unlock** `(account, title, achievement)`: unlock time, progress percent, grade hint, the
  network that recorded it. The first recorded unlock wins and never moves.
* **Title history** `(account, title, network)`: first seen, last played.

Every request names the caller's network and the title as that network knows it. See
[docs/protocol.md](docs/protocol.md), [docs/adapter-guide.md](docs/adapter-guide.md) and
[docs/deploy.md](docs/deploy.md).

## Run

```sh
cp example.env .env   # fill in required values
set -a; . ./.env; set +a
GOWORK=off go run ./cmd/achievements
```

Tests need PostgreSQL: `ACHIEVEMENTS_TEST_DATABASE_URL=postgres://… GOWORK=off go test ./...`
(the tests truncate the tables).
