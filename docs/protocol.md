# Protocol: achievements

| Client | Surface |
| --- | --- |
| console adapters (`np-trophy`, later `x360-xstats`/`x360-progress`, `ps5-trophy`, `xbl`) | gRPC `openpak.achievements.v1.Achievements` on 20221, `x-internal-key` metadata |
| website (PS3 trophy page) | `GET /v1/users/{account}/trophies` on 20220, `Authorization: Bearer <key>` |
| website, phone, other readers | `GET /internal/accounts/{account}/achievements[?network=&title=&progress=1]`, `X-Internal-Key` |
| account-erasure finaliser | `DELETE /internal/accounts/{account}/achievements`, `X-Internal-Key` |

## Naming a title

Every gRPC request carries `TitleRef{network, title}`:

* `network` is the caller's account-core link namespace: `np`, `x360`, `xbox`, `switch`.
* `title` is the title as that network knows it (`NPWR04270_00`, an Xbox 360 title id, a Switch
  application id). `title_keys` maps `(network, title)` to the neutral key; an unmapped id creates
  the title `<network>:<id>` on first write, a read of an unwritten title is empty. With `network`
  empty, `title` is the neutral key itself.

Operators join networks with `MapTitle(title, name, network, native_id[, cross_network])`: one
neutral title, one mapping per native id. A mapping that already holds rows under another key
refuses to move. Several native ids may map to one key (PS4 and PS5 builds of a cross-gen game, PS3
and PS4 of a remaster) only when they share the same achievement ids; sets that differ (Terraria on
Xbox 360 against PlayStation) keep their own keys. Seeded: `terraria` (PS3 `NPWR04270_00`),
`minecraft` (`xbox` `2047319603` + `switch` `0100D71004694000`), `minecraft-dungeons` (`xbox`
`1739551181` & `1739375565` + `switch` `01006C100EC08000`), `minecraft-dungeons-2` (`xbox` `1805509784` +
`switch` `0100A7C01B792000`), `minecraft-legends` (`xbox` `1639060910` + `switch`
`01007C6012CC8000`), `grounded` (`xbox` `2105342780` + `switch` `01006F301AE9C000`),
`crash-team-racing-nitro-fueled` (`switch` `0100F9F00C696000`), and `astroneer` (`switch`
`0100E63013E60000`).

`cross_network` (default true) is the visibility rule: a title that opts out shows each network
only the rows it wrote itself.

## Catalogue

`UpsertCatalogue(ref, title_name, groups[], items[])` stores what a console uploaded and never
deletes. Text fields (name, description, grade, image) overwrite only when non-empty; `points`,
`hidden` and `progress_target` only when the upload set them (they are `optional`); `position` when
non-zero. An item has: `id` (a string: the PS trophy index, an Xbox achievement id), `group_id`
(`default`, or a DLC group id), `kind` (`achievement`, or `avatar_award` for Xbox 360 avatar
awards), `name`, `description`, `grade` (`bronze|silver|gold|platinum`, `B S G P` accepted), `points`
(gamerscore; blank falls back to the grade value 15/30/90/180), `hidden`, `image` (an opaque ref
exactly as uploaded), `progress_target`.

`GetCatalogue(ref[, group_id, include_hidden])` returns groups and items; hidden items come back
without name, description and image unless `include_hidden`.

## Unlocks

`Unlock(ref, account, unlocks[])` takes up to 4096 items, each `achievement_id`, `unlocked_unix`
(0 = progress only), `progress` (percent), `grade` and `group_id` (hints for consoles that never
upload a catalogue). Rules, per `(account, title, achievement)`:

* The first recorded unlock time wins and never moves. A later sync with another time (earlier or
  later) is ignored. Consoles report the original time, so in practice this is the earliest.
* An unlock sets progress to 100; progress alone only grows.
* A grade or group hint fills in where none was stored; a catalogue grade or group, when present,
  is what reads return.
* The response lists each item as stored; `newly_unlocked` is true for the call that stored the
  unlock. Only that call announces it: a rewards event `achievement_unlocked.<title>` (id `ach:<title>:<achievement>:<account>`, so retries never
  count twice). It is also placed on the account core's event
  stream as `achievement.unlocked` (`account_id` = player, `subject_id` = `<title>/<achievement>`);
  the core has admitted the type since v0.19.2. Best effort.
* Duplicate ids in one call, an unknown grade, a time past 2100 or a non-UUID account are rejected.

Every unlock also touches the title history (`first_seen` = earliest of now and the unlock times,
`last_played` = latest unlock time, never in the future).

## Reads

* `ListUnlocks(ref, account[, group_id, include_progress])`: with a title, that title's rows; with
  only a network (`title` empty), every title mapped on that network, each with the network's own
  `native_id` (the lowest when several). Rows carry the resolved `group_id` and `grade`.
* `GetProgress(ref, account)`: `total` and `points_total` from the catalogue, `unlocked` and
  `points_earned` from the rows (an unlock without a catalogue row still counts, valued by grade),
  `percent`, `in_progress`, the earned count per grade and the same totals per group, so DLC groups
  and the base game each show their own bar.
* `ListTitles(account[, network])`: titles with history, most recently played first, with
  totals, the networks played on and the caller network's native id.
* `RecordTitle(ref, account[, title_name, played_unix])`: history without an unlock (an Xbox 360
  title-history sync).

## PS3 trophy shape

`GET /v1/users/{account}/trophies` (Bearer `ACHIEVEMENTS_INTERNAL_KEY`) answers np-trophy's private
API read: `{"games":[{"communication_id","trophies":[{"id","earned_at","grade"}]}]}`, for every
title mapped on `np` with numeric achievement ids, grades as `B S G P` or empty, `[]` when none.

## Companion collection

`GET /internal/accounts/{account}/achievement-collection` requires X-Internal-Key
and returns games grouped by title and recording network. Each game includes
name, network, mapped title_ids (all cross-network native ids when `cross_network` is true, or
only the recording network's ids when false) and recorded items with progress, optional
name, description, grade and unlocked_at. Hidden descriptions and names stay
private until unlock. Missing catalogue rows still count. This is a personal
history, not a count of all possible achievements.
