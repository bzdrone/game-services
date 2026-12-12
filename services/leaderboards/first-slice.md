# First slice: Time to Spare leaderboard

A public online board for Time to Spare: a signed-in player posts the result of a finished run, the service keeps each player's best score, and the top 100 are published as a static file anyone can read.

Status: deployed to development (2026-12-11), release `49c0042`, test players only; the current release is `b9245d7` (2026-12-12). Done-when items 1 to 4 are met; item 5 waits for an idle period. The decisions below were made on 2026-12-11, and the board's bounds and ruleset were agreed with Pocket Lab the same day. On 2026-12-12 Pocket Lab added DNFs to the score, and ruleset `1`'s bounds were raised to match in release `b9245d7`, deployed to development the same day.

## Decisions (2026-12-11)

- **Public board.** Anyone can read it. Friends boards would need a friend list, which does not exist.
- **Accepted scores appear at once, unmarked.** There is no replay verification yet. A later verification system may remove scores, but the board does not show a pending state.
- **Storage:** DynamoDB on-demand, in the leaderboard's own table, as the [shared design](../../README.md#proposed-shared-design) proposes: one table per service.
- **A result carries the score, the ruleset and when the run finished.** The player comes from the access token. No splits, spending or input log in this slice.

## In scope

- Post a finished run's result with an access token from the [login service](../login/README.md).
- Keep each player's best score per board. A result that does not beat it is accepted and not stored.
- Publish each board's top 100 as a JSON file on S3 behind CloudFront, so reading a board never invokes the function.
- Remove a player's entries when the player is deleted (`DELETE /v1/me`), and republish the boards they were on.
- Reject implausible scores with per-board bounds before any database work.
- Local server support, tests, and a `gsclient` command that posts a result.
- Additions to the [deployment contract](../../docs/DEPLOYMENT.md#leaderboard-slice), so Project Hosting can deploy it.

## Out of scope

Replay verification and input logs, per-stage splits and other plausibility data, friends boards, a player's rank outside the top 100, result history, updating board entries when a player renames, and bans (banning is not built in login either). Each can follow without changing the route below; see [Later](#later).

## Boards

A board is a game and a ruleset version, so a balance change starts a new board instead of mixing incomparable scores. Boards are defined in the service's code, which is their one authoritative home; adding a board is a release.

| Board | Ruleset | Order | Score | Bounds |
|---|---|---|---|---|
| `time-to-spare` | `1` | higher is better | stages cleared × 100000, plus banked time left after Service Park purchases in deciseconds (at most an hour); a finish clears all 8 stages, so every finish ranks above every DNF | `0` to `836000` |

- Scores are whole numbers, as Pocket Lab's local leaderboard stores them.
- **Ties:** on an equal score, the earlier best ranks higher. Order is set by the server's receipt time, never the device clock.

## API

One new route, behind the JWT authorizer. Errors use the existing shape, `{"error": {"code": "...", "message": "..."}}`, and unknown JSON fields are refused, as on every route.

| Route | Auth | Purpose |
|---|---|---|
| `POST /v1/results` | access token | Post the player's own result for a finished run. Returns whether it is the player's new best, the best score, the player's rank if in the top 100, and the board's file URL. `200` |
| `<board files>/<board>/<ruleset>.json` | none | The published top 100. A static file on S3 behind CloudFront, not an API route |

Example:

```
POST /v1/results {"board": "time-to-spare", "ruleset": "1", "score": 426,
               "finished_at": "2026-12-11T17:02:41Z"}
→ 200 {"improved": true, "best_score": 426, "rank": 12,
       "board_url": "https://<board files>/time-to-spare/1.json"}
```

- **`finished_at`** is the device's time, in RFC 3339 with its UTC offset, used only for the date shown beside the entry. The date is published in that offset, so it is the day the player saw. It is optional: a handheld without a set clock leaves it out. A time before 2020 or more than a day ahead of the server is stored as unknown, not refused, so a wrong clock never loses a result.
- **`rank`** is the player's place in the published top 100 after this result, or `null` outside it.
- A result that does not beat the player's best returns `"improved": false` with the existing best and rank. Posting the same result twice is harmless, so a client can retry after a lost response.
- **One player's own result.** `/v1/results` always carries the result of the signed-in player, reported by that player's game. A result a game server reports for several players, such as a multiplayer match, is a different thing and would get its own route, such as `/v1/matches/{id}/result`, rather than sharing this one.

Errors, besides the authorizer's `401`:

| Status | Code | When |
|---|---|---|
| `413` | `body_too_large` | Body over 4 KB, refused before parsing |
| `400` | `invalid_json` | Not JSON, or an unknown or missing field |
| `400` | `unknown_board` | No such board and ruleset; a client on an old ruleset learns its board has closed |
| `400` | `invalid_score` | Not a bare whole number (a string, fraction, exponent or `null`), or outside the board's bounds |
| `404` | `player_not_found` | The player was deleted after the access token was issued |

## Published board

The file at `<board>/<ruleset>.json`, written with `Cache-Control: max-age=60`:

```json
{
  "board": "time-to-spare",
  "ruleset": "1",
  "order": "higher",
  "updated_at": "2026-12-11T17:02:42Z",
  "entries": [
    {"rank": 1, "player_id": "p_7k2...", "display_name": "Pilot 4821",
     "score": 426, "finished_on": "2026-12-11"}
  ]
}
```

- **Only what the board shows:** player ID (so a game can highlight its own player), display name, score, and the date the run finished, not the time. `finished_on` is absent when the device time was unknown.
- **A derived view.** The stored top list is the authority; the file is regenerated from it after each change. If writing the file fails, the next change rewrites it.
- Readers may see a board up to a minute old.

## Data

The leaderboard's own table, on-demand, with partition key `pk` and sort key `sk`, the same shape as login's:

| Item | `pk` | `sk` | Attributes |
|---|---|---|---|
| Best entry | `BOARD#<board>#<ruleset>` | `PLAYER#<player ID>` | score, display name, finished at, received at |
| Top list | `BOARD#<board>#<ruleset>` | `TOP` | version, and up to 100 entries with the published fields and received at |
| Board membership | `PLAYER#<player ID>` | `BOARD#<board>#<ruleset>` | none; lets deletion find the player's boards with one query |

- A new best writes the best entry and the membership in one transaction, conditional on the stored best being unchanged, so two results racing cannot lower a score.
- If the new best belongs in the top 100, the top list is rewritten, conditional on its version; on a conflict the function rereads it and retries up to twice. At most about 10 KB, well under DynamoDB's item limit.
- The display name is read from the player's login record when the result is posted, and kept with the entry. A rename shows on the board at the player's next new best.
- **Deletion:** `DELETE /v1/me` queries the player's membership partition, deletes each best entry and membership, removes the player from each top list they were on, and republishes those boards. A player is on few boards, so this is bounded.

## Flood resistance

The login slice's [rules](../login/first-slice.md#rules) apply. In order of cost, a submission passes:

1. API Gateway's JWT authorizer, then the route's throttle;
2. the 4 KB size limit, strict JSON, the board's existence and its score bounds, with no database work;
3. one read of the player's login record and one of their best entry;
4. only for a new best: the transaction, and for a new top-100 place, the top list's read and write and one S3 write.

Players need a guest identity, which costs a proof of work, and a run takes minutes to play, so the route's throttle can be low.

### Worst-case cost

The worst request is a new best that enters the top 100: one Lambda call, two small reads plus a top-list read of up to 10 KB, a two-item transaction, a top-list write of up to 10 KB, and one S3 PUT. A single guest can make nearly every request that kind by posting rising scores within the bounds, so price the throttle at that request:

```
worst-case daily cost ≈ route throttle rate × 86,400 × cost of the worst request
```

Check current API Gateway, Lambda, DynamoDB and S3 prices when setting the throttle.

## Privacy

- The board publishes guest display names and player IDs, both generated by the service. Player IDs are opaque and grant nothing.
- Only the date a run finished is published, not the time.
- Deleting a player removes their entries from storage and from the published files.

## Code layout

```
internal/leaderboards/  boards, posting results, top-list maintenance, the published file's format
internal/boardfiles/    writes board files: S3, a local folder, or memory for tests
internal/store/         a separate Leaderboard storage interface, DynamoDB and in-memory
internal/httpapi/       adds POST /v1/results; DELETE /v1/me removes leaderboard entries first
cmd/local/              writes board files to -boards-dir (default out/boards) and serves them at /boards/
cmd/gsclient/           adds `result BOARD RULESET SCORE` and `board FILE_URL`
```

The function gained the AWS SDK for Go v2 S3 client (`github.com/aws/aws-sdk-go-v2/service/s3`), approved on 2026-12-11. The DynamoDB leaderboard store has no automated tests, like the login store: DynamoDB Local is not set up.

Results, 2026-12-11: unit and handler tests pass, including the race detector on the leaderboard and handler packages. Against the local server, `gsclient` created two players, posted results (a new best, a worse result, an unknown ruleset refused), read the published file, and deleted a player, whose entry left the file.

Results against the development deployment, 2026-12-11, after Project Hosting applied the contract additions:
- **Rejections:** `POST /v1/results` with no token and with a forged token got `401` from the authorizer, without invoking the function. An unknown ruleset got `400 unknown_board`.
- **Results:** two new test players posted results. A worse result left the best unchanged (`improved: false`), and the higher score took rank 1.
- **Board file:** read through CloudFront as `application/json` with `Cache-Control: public, max-age=60`, in the right order, with `finished_on` dates.
- **Deletion:** each deleted player's entry left the file once the cache expired. Afterwards the table held only the board's empty top list, and the file listed no entries. Both test players' credentials were removed.

## Testing

- **Unit tests** for bounds, ordering and ties, the top list (insertion, a player moving up, the 101st entry falling off), publishing, and deletion, with the in-memory store and a fake publisher.
- **Rejection-order tests:** an oversized body, an unknown board and an out-of-bounds score cause no database read.
- **Races:** two results for the same player and two players racing for the top list each end with the correct best and list.
- **End to end:** `gsclient` posts results against the local server, then the development deployment, reads the published file through CloudFront, deletes the player and sees the entry gone.

## Done when

Items 1 to 4 met on 2026-12-11; item 5 is open.

1. Unit tests pass, and `gsclient` completes create → result → read board → delete against the local server.
2. Project Hosting has reviewed and applied the [contract additions](../../docs/DEPLOYMENT.md#leaderboard-slice) to the development environment.
3. The same flow passes against the development deployment, with the board file served by CloudFront.
4. A request with a missing or forged token, and one with an unknown board, are rejected; the first without invoking the function.
5. After an idle period, the bill shows nothing new beyond storage and logs.

## Later

- **Splits and spending** as extra optional fields, for stronger plausibility checks.
- **Replay verification:** an input log stored on S3, a queue to the replay system, and a verdict route players cannot call, as the [leaderboard design](README.md#proposed-architecture) proposes. Needs deterministic replays from Pocket Lab.
- **Rename propagation,** if stale names on the board turn out to matter.
- **Friends boards,** once players can link to each other.

## For Pocket Lab

- The game queues a qualifying run's result locally, then posts it with its access token, refreshing once on a `401`. Posting the same result again is harmless, so the queue can retry until it gets a `200`.
- The response's `rank` and `improved` give the signed-in scoreboard what it needs; the board itself is read from the published file.
- Pocket Lab owns the score, its bounds and the ruleset version; a change to any of them is agreed here before the game ships it.
