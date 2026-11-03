# Changelog — achievements

`git log` stays the source of truth; this file is the readable summary.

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
- A new unlock is announced on the account core's stream (`achievement.unlocked`) and, when
  `REWARDS_EVENTS_URL`/`KEY` are set, as a rewards event.
