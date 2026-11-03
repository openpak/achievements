# Adapter guide

For the owners of `x360-xstats`/`x360-progress`, `ps5-trophy`, `xbl` and any other service that
shows achievements. Read [protocol.md](protocol.md) first. The rule (board #40): the adapter keeps
the wire (codecs, ids, signatures) and the core keeps the data. Reference adapter: `np-trophy`
(PS3), which replaced its own table with this service.

## What an adapter does

1. Map the console identity (NpId, XUID, profile id) to a core account id through the account
   core's links. The service only takes account ids.
2. Name the title: `TitleRef{network, title}` with your link namespace and the title id as the
   console knows it. Operators `MapTitle` a native id to an existing key to share a history.
3. Upload what the console gives you with `UpsertCatalogue` (when it gives you anything), then send
   unlocks with `Unlock`. Never keep an unlock table of your own.
4. Render your wire from `ListUnlocks`, `GetProgress`, `GetCatalogue`, `ListTitles`.
5. Env: `<SERVICE>_ACHIEVEMENTS_ADDR` (`openpak-achievements:20221`) and `..._KEY`
   (`ACHIEVEMENTS_INTERNAL_KEY`), sent as gRPC metadata `x-internal-key`. Generate the client from
   `proto/openpak/achievements/v1/achievements.proto` into your own `internal/achievementspb`
   (np-trophy is the pattern, with a fake server for tests).

## Per console

### PlayStation 3 (`np-trophy`, done)

* `network = "np"`, title = the communication id, achievement id = the trophy index as a decimal
  string, grade letter as the hint (`B S G P`). The console uploads no catalogue (TROPCONF travels
  inside the game), so the PS3 side is unlock-only.
* `Games` is `ListUnlocks(network "np", title empty)`: it returns every title mapped on `np`,
  PS3, PS4 and PS5 communication ids included, under the caller's lowest native id.

### PlayStation 4 and 5 (`ps5-trophy`, `ps4-*`)

* Same `network = "np"`; the trophy set package gives the catalogue. At set registration call
  `UpsertCatalogue` with the groups (`default` base game plus one group per DLC pack, ids as in
  the package), and each trophy: `grade`, `hidden`, `name`, `description`, `image` (the package's
  icon path), `progress_target` for PS5 progress trophies.
* Progress trophies: `Unlock` with `progress` below 100 and no time keeps `in_progress`; reaching
  the target is an `Unlock` with the time. `GetProgress` gives the per-group counts and points the
  trophy level and tier are computed from; compute level and tier in the adapter from `points_earned`
  across `ListTitles` (the service stores points, not Sony's level table).
* One history across PS3, PS4, PS5: `MapTitle` each communication id of one game to the same title
  key when the trophy ids are shared (cross-gen). Sets that differ keep separate keys.
* Do not tag the PS5 trophy service while it is memory-only (board #40, decision 4); front this
  service first.

### Xbox 360 (`x360-xstats` service 35, `x360-progress`)

* `network = "x360"`, title = the title id in hex. The console syncs three lists: titles played,
  achievements and avatar awards.
* Titles played: `RecordTitle` per title (with `played_unix` and the name). Achievements:
  `UpsertCatalogue` with what the title's XDBF gave the console (name, description, `points` =
  gamerscore, `hidden`, `image` = the image id as the console sent it), then `Unlock` with the
  unlock times. Avatar awards: catalogue items with `kind = "avatar_award"`, unlocked the same way.
  The service stores only what is uploaded; there is no server-side XDBF.
* The service-35 sync becomes diff and upload: send only the rows the console reported since its
  last sync (the unlock call is idempotent, so a repeat is harmless).
* `x360-progress` becomes the read front: title history is `ListTitles`, achievements are
  `GetCatalogue` plus `ListUnlocks`, awards are the `avatar_award` items. The empty-reply stub
  disappears; do not add a second store there.
* The JSON `profiles` in `X360_XSTATS_STATE` migrate with one `Unlock` batch per title and
  `RecordTitle` per title; use the stored times so first-wins keeps them.

### Xbox (`xbl`, modern XSAPI) and Switch

* `xbl` achievements answer from `ListUnlocks`/`GetProgress`/`GetCatalogue` with `network = "xbox"`
  (or `x360` for back-compat sets); a title that exists on both Xbox generations with one achievement
  set maps both ids to one key.
* Switch has no achievement system; badges would use `network = "switch"`.

## Checklist

* Calls carry `x-internal-key`; the adapter has no database for unlocks.
* Write tests against a fake achievements server (see np-trophy's `internal/fakeachievements`).
* Account erasure needs nothing from you: the finaliser calls
  `DELETE /internal/accounts/{account}/achievements`.

## Message sizes

List calls can exceed gRPC's 4 MB default reply size (nx-pctl hit 5 MB for one device against the
parental core). Adapters must raise `MaxCallRecvMsgSize` on the client, or page the list and keep pages
small. Server-side, keep list replies bounded (page size caps) so one account cannot force a huge reply.
