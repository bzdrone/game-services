# Deployment contract

What the Game Services API needs from whoever hosts it. This repository holds the code and this contract; it holds no infrastructure code, account details or deployment configuration.

Status: covers the guest login [first slice](../services/login/first-slice.md) and the [leaderboard slice](#leaderboard-slice). Project Hosting deployed a development environment from this contract on 2026-12-10; see the [first slice](../services/login/first-slice.md) for test results. Since 2026-12-11 that deployment also has the [operational settings](#operational-settings), its own [budget cutoff](#budget-cutoff), an issuer on the host's own domain, and the leaderboard slice. Values marked *suggested* are starting points for the host to decide.

## Who owns what

| Where | Owns |
|---|---|
| Game Services (this repository) | Service code, the build, and this contract. Changes to the contract are listed here before they are needed |
| Project Hosting, reusable modules | A Terraform module for a Lambda function behind an HTTP API, written without account details |
| Project Hosting, private configuration | The deployment: Terraform state, the account, the DynamoDB table, key parameters, static files, throttle settings, the budget cutoff, and reviewed applies |

Game Services does not apply infrastructure changes. A service release that needs a new route, setting, permission or resource says so in this contract, and Project Hosting updates the deployment before that release goes out.

## Build artifact

- One binary, `bootstrap`, for Linux on arm64, built from `./cmd/api`:

  ```
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags lambda.norpc -trimpath -ldflags "-s -w" -o out/lambda/bootstrap ./cmd/api
  ```

- Zipped with `bootstrap` at the root of the zip and its executable flag set. A zip made on Windows loses the flag; `build-lambda-zip` from `aws-lambda-go` sets it.
- Built from a named commit, so every deployment can be traced to its source.

**How a build is deployed:** Project Hosting deploys every build. Each one is built from a clean tree at a named commit; the host checks the zip's hash, plans the change, and applies it after review. A release that also changes the contract goes out in the same reviewed apply as its infrastructure. Nothing waits for a faster path: a release mechanism of the host's own, such as a role scoped to the function or a pipeline before production, is deferred by the host and is not needed to ship.

## Lambda function

| Setting | Value |
|---|---|
| Runtime | `provided.al2023` (OS-only), handler `bootstrap` |
| Architecture | `arm64` |
| Memory | 128 MB (*suggested*; raise if cold starts are slow, since CPU scales with memory) |
| Timeout | 10 seconds (*suggested*) |
| Network | No VPC |
| Logs | Its own CloudWatch log group, created by the deployment, 7-day retention. Logs carry IP addresses, never tokens |

Environment variables, all required. The function refuses to start without them:

| Variable | Meaning |
|---|---|
| `TABLE_NAME` | The DynamoDB table |
| `ISSUER` | The HTTPS base URL that serves the `.well-known` files. Must match the JWT authorizer's issuer exactly |
| `SIGNING_KEY_ID` | The key ID (`kid`) put in access tokens and published in the JWKS |
| `SIGNING_KEY_PARAM` | Name of the SSM parameter holding the RSA private key |
| `MAC_KEY_PARAM` | Name of the SSM parameter holding the HMAC key |
| `POW_DIFFICULTY_PARAM` | Name of the SSM parameter holding the proof-of-work difficulty; see [Proof-of-work difficulty at run time](#proof-of-work-difficulty-at-run-time) |

**Contract change, deployed 2026-12-11.** `POW_DIFFICULTY_PARAM` replaced `POW_DIFFICULTY`, which held the difficulty itself, from commit `c1e61c4`. Builds before it read only `POW_DIFFICULTY`, and later builds refuse to start without `POW_DIFFICULTY_PARAM`. So deploying across that commit, in either direction, changes the difficulty parameter, the function's permission to read it and the variable in the same change.

## DynamoDB table

- On-demand billing.
- Partition key `pk` (string), sort key `sk` (string). No indexes, no TTL, no streams.
- The table name is the host's choice and reaches the function through `TABLE_NAME`.
- Backups and deletion protection are the host's choice. The data is player identities: losing it signs every guest out for good.

## Permissions

The function's role needs only:

- **DynamoDB, on this table only:** `GetItem`, `PutItem`, `UpdateItem`, `Query`, `BatchWriteItem`. Creating a player uses `TransactWriteItems`, which is authorized by `PutItem` on each item.
- **SSM:** `ssm:GetParameter` on the two key parameters and the difficulty parameter only. The parameters use the AWS-managed key, which should need no separate KMS permission; confirm on the first apply.
- **Logs:** writing to its own log group.

## Key parameters

Two SSM Parameter Store SecureStrings, using the AWS-managed key (no monthly charge):

| Parameter | Contents |
|---|---|
| Signing key | RSA private key, 2048 bits or more, PKCS#8 PEM |
| HMAC key | At least 32 random bytes, standard base64. Signs refresh tokens and proof-of-work challenges |

- Created once by an operator, outside Terraform, so the private keys never enter Terraform state. Terraform refers to the parameter names only.
- Replacing the HMAC key signs out every player, since their refresh tokens stop verifying. Replacing the signing key needs the rotation steps in the [first slice](../services/login/first-slice.md#tokens).
- `gskeys` in this repository does this. It generates both keys in memory, stores them as SecureStrings, reads the signing key back to check it, and writes the two `.well-known` files from the public key. Private keys are never written to disk or printed, and existing parameters are never replaced. Without `-yes` it only prints what it would do:

  ```
  go run ./cmd/gskeys create -issuer <issuer> -key-id <kid> \
    -signing-key-param <name> -mac-key-param <name> \
    -profile <profile> -region <region> -tag Project=... -tag Service=... \
    -out out/well-known/<kid> [-yes]
  ```

  `gskeys files` rebuilds the two files from the stored signing key and changes nothing in AWS. The operator needs `ssm:GetParameter` and `ssm:PutParameter` on the two parameters, plus `ssm:AddTagsToResource` when tagging.

## HTTP API

API Gateway HTTP API, payload format 2.0, one stage.

| Route | JWT authorizer |
|---|---|
| `GET /v1/challenges` | no |
| `POST /v1/players` | no |
| `POST /v1/sessions` | no |
| `GET /v1/me` | yes |
| `PUT /v1/me/display-name` | yes |
| `DELETE /v1/me` | yes |

- Only these routes. No `$default` or catch-all route, so unknown paths are rejected by API Gateway without invoking the function.
- **JWT authorizer:** identity source the `Authorization` header; issuer `ISSUER`; audience `game-services`.
- **Throttling** (*suggested* for a development deployment; set from the worst-case cost formula in the [first slice](../services/login/first-slice.md#worst-case-cost)):

  | Scope | Rate per second | Burst |
  |---|---|---|
  | Stage default | 10 | 20 |
  | `GET /v1/challenges` | 2 | 5 |
  | `POST /v1/players` | 1 | 2 |
  | `POST /v1/sessions` | 5 | 10 |

  Two limits of these throttles, found on the development deployment:

  - **The JWT authorizer acts before throttling.** With every throttle at zero, requests to `/v1/me` with a missing or fake token still got `401` from the authorizer, not `429`. So throttles do not limit requests the authorizer rejects; only API Gateway's account-wide limit does, and it is far higher. Whether those requests are billed is an [open question](#open-questions).
  - **The stage default may apply to each route separately.** AWS's documentation does not say whether it is one limit shared by every route without its own throttle, or one limit for each. If it is per route, the three `/v1/me` routes allow 10 requests a second each, and the worst case is about 38 requests a second, not 10. Giving every route its own throttle removes the doubt. The development deployment's `normal` profile still leaves the three `/v1/me` routes on the stage default; the host accepted that uncertainty for development.

- No CORS: clients are games, not web pages.

## Static files

At `ISSUER`, over HTTPS, as `application/json`:

- `/.well-known/openid-configuration`, naming the issuer and `jwks_uri`
- `/.well-known/jwks.json`, holding the public key with its `kid`

Served from S3 behind CloudFront, so reading them never invokes the function. API Gateway's authorizer fetches them to check tokens, and also when the authorizer is created: the files must be served before the deployment that creates it. So the keys and these files come before the API's routes, not after. The issuer URL should stay fixed for the life of the keys. Use a hostname on a domain the host controls, not CloudFront's default name, which belongs to one distribution: with its own hostname, the distribution behind it can be replaced without changing the issuer.

Changing the issuer still costs every player a token refresh:
- **Access tokens:** they name the issuer, so the authorizer rejects every access token issued before the change with `401`.
- **Refresh tokens:** they do not name the issuer. A client that refreshes once on a `401` gets a token naming the new issuer and carries on without signing in again.

The development deployment moved from CloudFront's default name to the host's own domain on 2026-12-11, with the same keys. A session created before the move recovered after one refresh. Changing the issuer needs, in one approved change:
1. the authorizer's issuer;
2. the function's `ISSUER`;
3. both files, rebuilt with `gskeys files`, with `issuer` and `jwks_uri` updated (`jwks.json` is unchanged).

## Operational settings

Status: built by the host and deployed to development on 2026-12-11. Every requirement below is met there:
- **Profiles:** `normal` and `paused`, in a reviewed file in the host's deployment configuration.
- **Applies:** the throttles, the reserved concurrency and the difficulty are set when they are created and ignored after that.
- **Operator command:** `status` shows the live values and the profile they match, and `apply <profile>` switches profile.
- **Leaving `paused`:** the command refuses unless the operator confirms it explicitly.
- **Tested:** a paused round trip, with a plan taken while paused that showed no changes.

Some settings are infrastructure: they describe what exists and how it is wired, and change through a reviewed apply. Others are operational: an operator or the budget cutoff changes them while the service runs, in seconds and without an apply. Mixing the two means either a routine apply quietly undoes an operator's change, or an urgent change waits for a reviewed apply.

| Infrastructure: changed by an apply | Operational: changed while running |
|---|---|
| Routes, the JWT authorizer and the issuer | The stage-wide throttle and each route's own throttle |
| The table, permissions and key parameter names | The function's reserved concurrency (0 turns it off) |
| The function's runtime, memory, timeout and environment | The proof-of-work difficulty |
| Log retention | |

What the service needs from the host:

- **Named profiles.** The standard values are named profiles in one reviewed file in the host's deployment configuration, changed through review like any other code. The apply reads it for the starting values, and the operator command reads the same file, so there is one source. There are at least two profiles, `normal` and `paused`. Each profile sets:
  - the stage-wide throttle;
  - an entry for **every** route, not only the unauthenticated ones: its own throttle, or explicitly the stage default;
  - the function's reserved concurrency: none for `normal`, 0 for `paused`;
  - the proof-of-work difficulty, once it is a [parameter](#proof-of-work-difficulty-at-run-time). `paused` leaves it unchanged.

  An attack profile with lower throttles and a higher difficulty can follow when needed.
- **Applies set values once.** A new deployment starts on `normal`. After that, a routine apply never changes the live operational values.
- **One action switches profile.** Applying a profile changes every setting in it, so applying `paused` does what the budget cutoff does, and applying `normal` undoes it. `paused` sets every route's own throttle to zero as well as the stage-wide one, because a route's own limits override the stage's.
- **The live state is visible.** A status check shows the live values, which profile they match, and any value that matches none. Plans no longer show these values, so this check takes their place.
- **New routes go into every profile first.** Applies leave route throttles alone, so a new route would start on the stage-wide throttle. A release that adds a route adds it to every profile before the route is deployed, and the operator command refuses a profile that lacks a live route.
- **Leaving `paused` is an explicit, approved action**, like any other recovery from the budget cutoff.

The profile file and the operator command belong to the host. The budget cutoff does not read the profiles: it pauses every route that exists on the API, read live, so a route missing from the profiles is paused too.

### Proof-of-work difficulty at run time

Built, and deployed to development on 2026-12-11 (see the [contract change](#lambda-function)):

- `POW_DIFFICULTY_PARAM` names a plain String SSM parameter holding the difficulty as a decimal number from 0 to 32. Surrounding white space is ignored.
- The function reads it when it starts and refuses to start if that read fails or the value is invalid.
- After that, the first request that arrives a minute or more after the last read reads it again, with a 2-second limit. If that read fails or the value is invalid, the function keeps the last good value, logs why, and does not try again for another minute. A change of value is logged too.
- The function's role needs `ssm:GetParameter` on that parameter.
- The deployment creates the parameter with the `normal` difficulty and ignores later changes to its value.
- After a raise, a client that solved a challenge at the old difficulty gets `400 difficulty_raised` and fetches a new challenge, as it does today. A challenge issued at a higher difficulty is still accepted after a lowering. Function instances may disagree for up to a minute.

## Budget cutoff

Built by the host and deployed to development on 2026-12-11:
- **Trigger:** the account's budget notification invokes the API's own cutoff function.
- **Order:** the cutoff zeroes the throttles first, then the function's concurrency.
- **Report:** it sends a status report, and failures raise an alarm.
- **Recovery:** only manual and approved, by applying `normal`.

It was tested by invoking the cutoff function directly with a synthetic notification. It has not been tested with a real budget notification, because that would also trigger the account's other cutoffs. It is best effort, not a spending cap.

The cutoff turns the API off in two ways (first proposed in [Leaderboards](../services/leaderboards/README.md#budget-cutoff-proposed)):

- It sets the stage-wide throttle and every route's throttle to zero, as the `paused` profile does. API Gateway then answers the routes without a login with `429`. On routes behind the JWT authorizer, the authorizer acts first: a missing, forged or expired token still gets `401`, and a valid token is expected to get `429` (not yet observed). None of these requests reaches the function.
- It sets the function's reserved concurrency to 0, so the function stays off even if the throttles change. With only the function off, API Gateway answers requests that would reach it with `503`.

Neither may be undone by a routine apply; see [Operational settings](#operational-settings). Turning the API back on is an explicit, approved action.

Observed on the development deployment (2026-12-11), in a manual test that was fully reversed: reserved concurrency 0 can be set and removed even though the account's concurrency limit is low, and it took nothing from the account's pool. Zero throttles gave `429` on the routes without a login within 15 seconds, and `/v1/me` with a missing or fake token got `401`. The function ran no times while it was off or paused.

The cutoff stops the function and the database, not API Gateway. API Gateway counted the `429`s and `401`s as requests. If counted requests are billed, a paused API still costs a small amount for each request during a flood; see [Open questions](#open-questions).

## Idle cost

With no traffic: table storage, logs, and the budget cutoff's two alarms. No KMS customer keys, Secrets Manager secrets, NAT gateways, load balancers, provisioned concurrency or always-on instances.

## Leaderboard slice

Status: deployed to development on 2026-12-11 with release `49c0042`, which adds the [leaderboard first slice](../services/leaderboards/first-slice.md). Release `b9245d7` (deployed 2026-12-12) only raises Time to Spare's score bound and needs nothing new. Every requirement below is met there. Builds from that release on refuse to start without these variables; the build before it ignores them, so it remains a rollback.

**Environment variables,** all required by that release; it refuses to start without them, as with the others:

| Variable | Meaning |
|---|---|
| `LEADERBOARD_TABLE_NAME` | The leaderboard's own DynamoDB table |
| `BOARD_BUCKET` | The S3 bucket the published board files go in |
| `BOARD_PREFIX` | The key prefix in that bucket, such as `leaderboards/`. The function writes nothing outside it |
| `BOARD_URL` | The public HTTPS URL that serves that prefix, returned to clients as `board_url` |

So, as with `POW_DIFFICULTY_PARAM`, deploying across that release changes the variables, the new resources and the permissions in the same change.

**A second DynamoDB table,** the same shape as the first: on-demand, `pk` and `sk` strings, no indexes, TTL or streams. Backups and deletion protection are the host's choice. Losing it loses scores, not identities.

**Permissions,** added to the function's role:

- **DynamoDB, on the leaderboard table only:** `GetItem`, `PutItem`, `DeleteItem`, `Query`. A new best and a removal are each a `TransactWriteItems`, authorized by `PutItem` or `DeleteItem` on each item.
- **S3:** `s3:PutObject` on `BOARD_BUCKET` under `BOARD_PREFIX` only. No reads, lists or deletes: a board that loses entries is rewritten, not deleted.
- The existing table's permissions are unchanged. Posting a result reads the player's login record, which they already allow. `DELETE /v1/me` now also uses the leaderboard table and S3.

**HTTP API:** one new route.

| Route | JWT authorizer | Throttle (*suggested* for development) |
|---|---|---|
| `POST /v1/results` | yes | 1 per second, burst 2 |

- It goes into every operational profile before it is deployed, as [operational settings](#operational-settings) require: its own throttle in `normal`, zero in `paused`.
- The budget cutoff needs no change: it pauses every live route.

**Board files:**

- Served over HTTPS at `BOARD_URL`, as `application/json`, from S3 behind CloudFront, so reading a board never invokes the function.
- The function writes each file with `Cache-Control: max-age=60`. CloudFront should honour it, or cache board files for at most a minute.
- Which distribution serves them is the host's choice. A path on the distribution that serves the `.well-known` files is enough, provided the function's write permission stops at `BOARD_PREFIX`, so it can never change the issuer's files. A distribution of its own could also be turned off by the budget cutoff on its own.
- **As deployed:** the host serves board files from a distribution of its own, on a hostname for files the services publish, separate from the issuer's. The budget cutoff does not turn it off yet, as it does not turn off the issuer's; the host monitors both.

**Idle cost:** the second table's storage and a few kilobytes of board files. No new always-on resources.

## Google linking slice (proposed)

Not deployed. What a release with [Google account linking](../services/login/google-linking.md) needs, beyond the leaderboard slice:

**Environment variable,** optional:

| Variable | Meaning |
|---|---|
| `GOOGLE_CLIENT_ID` | The Google OAuth client ID, of type Desktop app. Public. Unset, the function starts as before and both new routes answer `503 linking_unavailable` |

**Permissions,** added on the login table: `ConditionCheckItem` and `DeleteItem`. The leaderboard table's are unchanged.

**Outbound HTTPS** from the function to `www.googleapis.com`, for Google's keys. A function outside a VPC has it already.

**HTTP API:** two new routes.

| Route | JWT authorizer | Throttle (*suggested* for development) |
|---|---|---|
| `POST /v1/me/link-nonces` | yes | 1 per second, burst 2 |
| `POST /v1/me/links/google` | yes | 1 per second, burst 2 |

They go into every operational profile before they are deployed: their throttles in `normal`, zero in `paused`.

**Static files,** on the issuer's host, from this repository's `site/login/`:

| Path | File | Content type |
|---|---|---|
| `/` | `index.html` | `text/html; charset=utf-8` |
| `/privacy` | `privacy.html` | `text/html; charset=utf-8` |

- Served with no `.html` in the address, since Google's consent screen and the game link to `/privacy`. Stored in S3 under a key without the extension, the content type must be set explicitly.
- No scripts, cookies or outside resources. A short cache, such as `max-age=300`, lets a corrected policy appear quickly.
- They must not replace or shadow the `.well-known` files.

**Mail:** `privacy@battlestuffsgv.net` forwarded to the operator. The policy names it, so it must deliver before the pages are published. How it is forwarded is the host's choice; it needs MX records on the domain.

**Data:** two new item kinds in the login table, a link lookup at (`GOOGLE#<sub>`, `LINK`) and the player's link at (`PLAYER#<id>`, `LINK#google`), and an `expires_at` attribute on linked players' refresh tokens. No new table, index or TTL.

**Idle cost:** none new.

## Server browser slice (proposed)

Not deployed. What a release with the [server browser first slice](../services/server-browser/first-slice.md) needs:

**Environment variable,** optional:

| Variable | Meaning |
|---|---|
| `SERVERS_TABLE_NAME` | The server browser's own DynamoDB table. Unset, the function starts as before and all five server browser routes answer `503 servers_unavailable` |

**A dedicated DynamoDB table:** on-demand billing, partition key `pk` (string) and sort key `sk` (string), no indexes, no streams, and **TTL enabled on the `ttl` attribute** (Unix epoch seconds). Backups and deletion protection are not needed for ephemeral 90-second server leases.

**Permissions,** added to the function's role when `SERVERS_TABLE_NAME` is set:

- **DynamoDB, on the server browser table only:** `GetItem`, `PutItem`, `UpdateItem`, `DeleteItem`, `Query`. `SaveServer` uses `TransactWriteItems` (`PutItem` on each item) and `DeleteServer` uses `DeleteItem` plus `TransactWriteItems` (`DeleteItem` on each item).
- `DELETE /v1/me` also deletes any servers registered by the player from this table.

**HTTP API:** five new routes, all behind the JWT authorizer. Add each route to every operational profile before deploying (`normal` throttle below; zero in `paused`):

| Route | JWT authorizer | Throttle (*suggested* for development) |
|---|---|---|
| `POST /v1/servers` | yes | 5 per second, burst 10 |
| `GET /v1/servers` | yes | 5 per second, burst 10 |
| `DELETE /v1/servers/{id}` | yes | 2 per second, burst 5 |
| `PUT /v1/servers/{id}/wan-port` | yes | 2 per second, burst 5 |
| `DELETE /v1/servers/{id}/wan-port` | yes | 2 per second, burst 5 |

- Keep the API Gateway endpoint IPv4-only (the default HTTP API endpoint type) so clients and servers behind a typical home NAT share one public IPv4 source address.

**Idle cost:** negligible table storage (empty when no servers are running). No new always-on resources.

## Open questions

- **Later:** a faster release path than a reviewed apply of the whole deployment, such as a scoped release role or a pipeline. The host has deferred it while the contract keeps changing; it blocks no release.
- **Whether throttled and authorizer-rejected requests are billed.** On the development deployment, rejected requests never invoked the function. API Gateway counted the `401`s and `429`s as requests, but not the `404`s for unknown routes. The bill check has started: a first, partial-day sample suggests the `401`s were not billed, and the `429`s are not yet on the bill. This matters most for `401`s: because the authorizer acts before throttling, a flood of requests with bad tokens is not limited by the stage or route throttles. If such requests are billed, its cost is bounded only by API Gateway's account-wide limit, and the budget cutoff does not stop it. That would break the first slice's [bounded total spend](../services/login/first-slice.md#rules) rule.
- Whether the stage default is one limit shared by every route without its own throttle, or one limit for each (see [HTTP API](#http-api)). Measuring it needs a request with a valid token, or giving every route its own throttle makes it moot. The host accepted it unsettled for development.
