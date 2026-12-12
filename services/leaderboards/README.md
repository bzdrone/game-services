# Leaderboards

Records and displays game scores or rankings.

The [first slice](first-slice.md), a public Time to Spare board, is deployed to development (2026-12-11), test players only. The rest below is a proposed design from early brainstorming, not built behavior.

## First client: Time to Spare

Pocket Lab's Time to Spare already has a settled local leaderboard (see Pocket Lab's `docs/LEADERBOARDS.md`):

- The score is stages cleared × 100,000, plus banked time left after Service Park purchases in deciseconds; higher is better.
- Runs that clear Stage 8 count, and since 2026-12-12 so do DNFs, which rank below every finish; see [development rulesets](#requested-development-rulesets).
- Runs are labelled automatically by day and daily run count (`10 Dec #3`, or `RUN #3` without a valid clock).

Pocket Lab deferred online leaderboards to a separate discussion. This service is that discussion. The time bank and Service Park are not built yet (Time to Spare Slice 2), so the score does not exist in the game yet.

## Decided so far

- **Cost scales with use.** No always-on servers. Nothing runs while no one is playing, and the first request after idle wakes the service.
- **Hosting:** AWS, with infrastructure in Terraform owned by Project Hosting. The leaderboard's needs will be added to the [deployment contract](../../docs/DEPLOYMENT.md).
- **Language:** Go. Chosen for low Lambda cost, fast cold starts, static typing, and its wide use for cloud services.
- **Replay verification** runs in a separate system that can run headless games. The leaderboard only stores replays and records verdicts.
- **Public boards** (2026-12-11). Anyone can read them; friends boards would need a friend list.
- **Accepted scores appear at once, unmarked** (2026-12-11). Verification, once it exists, may remove scores; the board shows no pending state.
- **Guests can post** (2026-12-12). Linking an outside account is optional. The operator can switch a board to linked players only if guests abuse it; entries already on the board stay until removed. See [account linking](../login/README.md#decided-guests-can-post-and-linking-stays-optional-2026-12-12).
- **Storage:** DynamoDB on-demand, in the leaderboard's own table (2026-12-11).
- **First submission format:** score, ruleset and finish time; the player comes from the access token (2026-12-11). Splits, spending and the input log come later. See the [first slice](first-slice.md).

## Proposed architecture

Leaderboards share the API, Go function and budget cutoff described in the [shared design](../../README.md#proposed-shared-design).

```
Game ──POST result──► API Gateway HTTP API ──► Lambda (Go) ──► DynamoDB (on-demand)
                                               ├─► S3: replay input log
                                               ├─► S3: top-N JSON ──► CloudFront ──► readers
                                               └─► SQS: "verify this result" ──► replay system
Replay system ──verdict──► private route ──► Lambda (Go)
```

- **Compute:** the shared Go Lambda function, using the OS-only runtime (`provided.al2023`) with a compiled `bootstrap` binary, on arm64 (Graviton), which costs less per millisecond than x86. Not attached to a VPC.
- **Front door:** API Gateway HTTP API, the cheapest option with built-in throttling. A REST API and WAF are deferred because they add fixed or higher costs.
- **Reads:** after each accepted score, write the board's top N to S3 as JSON and serve it through CloudFront, possibly using Project Hosting's private S3/CloudFront module. Reading the board never invokes Lambda.
- **Storage:** DynamoDB on-demand, with one partition per board and score as the sort key. Open question: PostgreSQL is more common in job postings; Aurora Serverless can pause when idle but resumes slowly.
- **Boards** are keyed by game and ruleset version, so balance changes do not mix incomparable scores.
- **Identity:** submissions carry an access token from the [login service](../login/README.md). Entries are keyed by player ID and shown with the player's display name. A guest identity is enough and needs no player input.
- **Offline play:** the game queues finished runs' results and uploads them later. The server's receipt time sets order; the device date is used only for the label.

## Score integrity

- Each submission carries the score, per-stage splits, Service Park spending, build/ruleset ID and the recorded input log.
- The server rejects implausible scores (for example, against par times) before storing them.
- Entries are `pending`, `verified` or `rejected`. Pending scores appear on the board, unmarked (decided 2026-12-11).
- The replay system reports its verdict through an authenticated internal route that players cannot call.
- For replays to work, the game must record a build/ruleset ID and simulate deterministically: fixed timestep, recorded seeds, no wall-clock dependence. This needs agreement with Pocket Lab.

## Cost and abuse limits

Avoid resources that charge while idle: NAT gateways, load balancers, RDS instances, WAF, customer-managed KMS keys and Secrets Manager secrets. Set CloudWatch log retention.

Pay-per-request also means abuse costs money, so cap it:

- throttling on the HTTP API stage (the main limit)
- small reserved concurrency on each Lambda function, if the account's concurrency quota allows it; low-quota accounts may not
- cheap request validation before database writes
- the existing account budget cutoff (below)

### Budget cutoff (proposed)

Project Hosting already runs an account-wide budget cutoff: an AWS Budgets notification goes to an SNS topic, and a Lambda function disables a CloudFront distribution. Its configuration and test status are Project Hosting's.

Proposal: add a second, separate subscriber to the same budget topic that turns the API off, leaving the tested video cutoff unchanged. It would:

- throttle the HTTP API stage and every route to zero, so requests are rejected before Lambda runs
- set reserved concurrency to 0 on the API functions (setting 0 takes nothing from the account's concurrency pool, and works even on a low-quota account, as tested on the login service's development deployment)
- disable the leaderboard's CloudFront distribution, if it has its own
- stop the replay queue from feeding the replay system, or let that system honor the same signal

Each of these settings must be ignored by normal Terraform applies, as the video cutoff does for CloudFront `enabled`. Otherwise an apply would silently turn the API back on. Recovery is an explicit, approved action. The deployment contract's [operational settings](../../docs/DEPLOYMENT.md#operational-settings) describe how throttles stay adjustable while applies leave them alone; the login API's development deployment has them since 2026-12-11.

Limits: billing data lags by hours, so this is not a hard cap. Fast abuse is stopped by throttling, not by the budget. The budget covers the whole account, not just the API, and re-enabling after the threshold may not trigger another notification that month.

The budget topic and cutoff infrastructure belong to Project Hosting, so this needs a hosting request and agreement there.

## Requested: development rulesets

Pocket Lab changed Time to Spare's rules on 2026-12-12 and asked for two changes here. The first is deployed to development; the second is open.

The new rules add checkpoint time boosts and a limit of 3 retries per run. A run that uses up its retries ends as a DNF and is reported too. The score is now one integer: stages cleared × 100,000, plus the banked deciseconds (still capped at 36,000). Finishes score 800,000 to 836,000 and DNFs score less. The board therefore ranks every finish above every DNF, with no new field.

Pocket Lab keeps ruleset `1` for these rules. That ruleset is still in development, and its board holds no real players' entries.

1. **Widen ruleset `1`'s bounds to `0`–`836000`.** Done in release `b9245d7`, deployed to development on 2026-12-12.
2. **Keep a ruleset open for development**, so rule changes never mix development scores with released ones. There are two ways to do it:
   - **A standing WIP ruleset.** Add ruleset `2` now, and always keep the newest ruleset as work in progress. Its bounds may change in place until it is released, and then the next number opens.
   - **An explicit dev ruleset**, for example `dev`, on every board. Its bounds and rules may change at any time, and its entries may be cleared. Released rulesets stay frozen.

## Open questions

- Which form should development rulesets take: a standing WIP ruleset, or an explicit dev ruleset? See [development rulesets](#requested-development-rulesets).
- Should a rename update the player's board entries at once, rather than at their next new best?
- How Pocket Lab integration is agreed: the [first slice](first-slice.md#for-pocket-lab) proposes the client's side.
