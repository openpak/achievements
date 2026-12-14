# Changelog — achievements

`git log` stays the source of truth; this file is the readable summary.

## v0.2.3 — 2026-12-14

- Handle termination during service restarts. Allow active requests up to six seconds to finish. Long-lived connections can close at the deadline.

## v0.2.2 — 2026-12-01

- Bump `github.com/openpak/rewards-emit` from `v0.1.0` to `v0.3.0` (`openpak/prds#70`): with `REWARDS_EMIT_DATABASE_URL` set, undelivered `achievement_unlocked.*` events persist in Postgres (`emit` schema) across restarts.

## v0.2.1 — 2026-11-04

- The `achievement.unlocked` announcement is always on; `ACHIEVEMENTS_ANNOUNCE` is gone (account core v0.19.2
  admits the type). `ACHIEVEMENTS_CORE_ADDRESS` and `_CORE_INTERNAL_KEY` are now required in practice.

## v0.2.0 — 2026-11-03
- Per-request logging: one slog line per HTTP request (method, path, status, ms) and per gRPC unary call (method, code, ms) on stderr via internal/httplog. Query strings, headers and bodies are never logged; /healthz and /metrics are skipped.

## v0.1.2 — 2026-11-03

- Adapter guide: gRPC message-size note (raise MaxCallRecvMsgSize or page lists).

## v0.1.1 — 2026-11-03

- The `achievement.unlocked` announcement on the account core's event stream is now opt-in
  (`ACHIEVEMENTS_ANNOUNCE=1`): the core's closed event set rejects the type, which logged an
  error per unlock. Rewards events are unchanged.

## v0.1.0 — 2026-11-03

- First release: the neutral achievements store (board #59, parent #40). Titles are keyed the
  same on every network (`title_keys` maps `(network, native id)`, seeded for Terraria PS3
  `NPWR04270_00`); a catalogue stored only as consoles uploaded it (groups and DLC packs, name,
  description, grade, points, hidden, image ref, progress target, kind `achievement` or
  `avatar_award`); unlocks `(account, title, achievement)` with the first recorded time kept,
  progress that only grows and a grade that fills in where empty; a title history per account
  and network; a per-title cross-network switch (default on).
- gRPC `openpak.achievements.v1.Achievements` on 20221: UpsertCatalogue, GetCatalogue, Unlock
  (batch, idempotent), ListUnlocks, GetProgress (totals and per group), ListTitles, RecordTitle,
  MapTitle.
- HTTP on 20220: `/healthz`, `GET /internal/accounts/{account}/achievements`, account erasure
  `DELETE`, and `GET /v1/users/{account}/trophies`, np-trophy's private API shape, so the
  website's PS3 trophy page can read the core directly.
- A new unlock is announced as a rewards event when `REWARDS_EVENTS_URL`/`KEY` are set.
