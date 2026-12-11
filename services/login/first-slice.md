# First slice: guest login

The first working service: players get a guest identity and tokens, and can read, rename and delete their own player record. Nothing else depends on it yet, so it can be built, tested and deployed on its own.

Status: built, and deployed by Project Hosting to a development environment on 2026-12-10. Done-when items 1, 2, 3 and 5 are met; item 4 (no idle charges) still needs a check of the bill after an idle period. Since 2026-12-11 the deployed build is commit `c1e61c4`, which reads the proof-of-work difficulty from an SSM parameter. Test players only. Since 2026-12-11 the API has its own budget cutoff and operational settings, and its issuer is on the host's own domain; see the [deployment contract](../../docs/DEPLOYMENT.md).

## Why this first

Every other service needs login. The Time to Spare leaderboard was the other candidate, but the game's score does not exist yet (its time bank is unbuilt). Guest login is small, useful on its own, and exercises the whole stack: Go on Lambda, the HTTP API, DynamoDB, signing keys, deployment and tests.

## In scope

- Create a guest player with a generated display name.
- Exchange a refresh token for a short-lived access token.
- Read your own player record, change your display name, and delete your player.
- Publish the public keys that verify access tokens, as static files.
- Flood resistance: clients do more work than the server, and bad requests are rejected as cheaply as possible (see [Flood resistance](#flood-resistance)).
- A local development server, automated tests, and a small command-line client that exercises the whole flow.
- A [deployment contract](../../docs/DEPLOYMENT.md) describing what the service needs, so Project Hosting can deploy it to a development environment with its own Terraform.

## Out of scope

Google and Facebook linking, device pairing, leaderboards, server registration, a custom domain, CI/CD, and budget-cutoff integration. The cutoff integration is required before real players use the service; until then the development deployment runs with tight throttling.

## API

All routes are under `/v1`, take and return JSON, and use HTTPS. Errors look like `{"error": {"code": "invalid_token", "message": "..."}}` with a matching HTTP status.

| Route | Auth | Purpose |
|---|---|---|
| `GET /v1/challenges` | none | Returns a fresh proof-of-work challenge and its difficulty. Stores nothing |
| `POST /v1/players` | proof of work | Create a guest. The body carries a solved challenge. Returns player ID, display name, refresh token, access token and its lifetime. `201` |
| `POST /v1/sessions` | refresh token in body | Returns a new access token. `401` if the refresh token is unknown or revoked |
| `GET /v1/me` | access token | Returns player ID, display name and creation time |
| `PUT /v1/me/display-name` | access token | Changes the display name. `400` if it breaks the rules below |
| `DELETE /v1/me` | access token | Deletes the player and all its refresh tokens. `204` |
| `/.well-known/openid-configuration`, `/.well-known/jwks.json` | none | Issuer metadata and public keys. Static files on S3 behind CloudFront, not API routes |

Example:

```
POST /v1/players {"challenge": "1797000120.20.q3....Zk...", "nonce": 81723}
→ 201 {"player_id": "p_7k2...", "display_name": "Pilot 4821",
       "refresh_token": "p_7k2....r_9fd....<secret>",
       "access_token": "eyJ...", "expires_in": 900}
```

## Tokens

**Access token:** a JWT signed with RS256 (RSA 2048), valid for 15 minutes.

- Claims: `iss` (the service), `aud` (`game-services`), `sub` (player ID), `iat`, `exp`. The header carries `kid`, the signing key's ID.
- No display name or other personal data in the token.
- RS256 because API Gateway's built-in JWT authorizer for HTTP APIs accepts only RSA signatures. That authorizer rejects missing, forged and expired tokens before Lambda runs. Ed25519 was the first choice but would force every check into the function.
- Asymmetric signing also means anything holding the public key can check tokens without calling the service. That matters later, when game servers check join tickets.

**Refresh token:** `<player ID>.<token ID>.<secret>.<tag>`. The secret is 32 random bytes; the tag is an HMAC-SHA256 of the other three parts under a server key. All parts are base64url-encoded.

- The tag lets the function reject forged or garbled tokens in microseconds, before any database read.
- The service stores only the SHA-256 hash of the secret, and compares in constant time. A slow password hash is unnecessary because the secret is random, not chosen by a person.
- Embedding the player and token IDs lets the service find the record with one read and no index.
- Valid until revoked. No expiry and no rotation in this slice. For a guest, the refresh token is the whole identity, and a rotation that fails mid-way (the client never receives the new token) would lose the identity permanently. Rotation can come with account linking, when a lost token is recoverable.

**Signing keys:**

- The RSA private key and the HMAC key (for refresh tokens and challenges) are stored in SSM Parameter Store as SecureStrings, using the AWS-managed key, so there is no monthly charge.
- An operator generates them once, outside Terraform, so the private keys never enter Terraform state. Terraform references only the parameter names.
- The function loads the key at cold start.
- The public key is published as a static JWKS file, with a static OpenID configuration file naming it, so API Gateway's authorizer can fetch it.
- Rotation: add a new key with a new `kid`, publish both public keys, sign with the new one, and remove the old one after 15 minutes. Not automated in this slice.

## Display names

- Generated at creation, for example `Pilot 4821`.
- Rules for changes: 3–16 characters; letters, digits, spaces, `-` and `_`; no leading or trailing space.
- A small blocklist rejects obvious abuse. Names are labels, not unique.
- The display name is the only player detail other players will see.

## Data

One DynamoDB table, on-demand billing, with partition key `pk` and sort key `sk`:

| Item | `pk` | `sk` | Attributes |
|---|---|---|---|
| Player | `PLAYER#<player ID>` | `PROFILE` | display name, created at, status (`active` or `banned`) |
| Refresh token | `PLAYER#<player ID>` | `REFRESH#<token ID>` | secret hash, created at, last used at |

- Deleting a player queries its partition and deletes every item.
- Banning (not built yet) sets the status and deletes the player's refresh tokens, so `POST /v1/sessions` refuses new access tokens without reading the profile. Existing access tokens run out within 15 minutes.
- Refresh token IDs are 128 random bits, base32-encoded, prefixed `r_`.
- Player IDs are derived from the proof-of-work challenge: its 16 random bytes, base32-encoded, prefixed `p_`. Creating the player is a conditional write that fails if the ID exists, so replaying a solved challenge cannot create a second player and needs no separate record of used challenges.

## Code layout

One Go module. Handlers are ordinary `net/http` handlers, so the same code runs on Lambda and as a local server.

```
go.mod
cmd/api/        Lambda entry point: adapts API Gateway events to net/http
cmd/local/      local HTTP server with an in-memory store
cmd/gsclient/   command-line client: create, me, refresh, rename, delete
cmd/gskeys/     key setup: creates both keys in SSM and writes the .well-known files
internal/app/      wires the service from keys and settings; serves .well-known locally
internal/httpapi/  routes, request parsing, error responses
internal/keys/     key generation and stored formats; key setup behind a storage interface
internal/login/    player logic and display names
internal/pow/      proof-of-work challenges: issue, verify, solve
internal/tokens/   JWT signing and verification, JWKS, refresh tokens, HMAC tags
internal/store/    storage interface, DynamoDB and in-memory versions
```

No infrastructure code lives here; see [AWS resources](#aws-resources).

Dependencies (approved):

- `github.com/aws/aws-lambda-go`
- AWS SDK for Go v2: DynamoDB and SSM clients
- `github.com/golang-jwt/jwt/v5`

Everything else, including RSA, HMAC and SHA-256, comes from the Go standard library.

### Building and running locally

The Lambda function runs on arm64, so its binary is cross-compiled for Linux on arm64. Go needs no C toolchain for this, so it builds the same way on Windows, macOS or Linux:

```
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags lambda.norpc -trimpath -ldflags "-s -w" -o out/lambda/bootstrap ./cmd/api
```

The `provided.al2023` runtime runs a file named `bootstrap`. A zip made on Windows loses the file's executable flag. Package it with `build-lambda-zip` from `aws-lambda-go`, which sets the flag.

To try the service locally:

```
go run ./cmd/local                  # listens on 127.0.0.1:8080, in-memory, keys regenerate on restart
go run ./cmd/gsclient create        # solves a challenge, saves credentials to out/gsclient-state.json
go run ./cmd/gsclient me | refresh | rename NAME | delete
go test ./...
```

## AWS resources

Project Hosting owns the Terraform: a reusable module for a Lambda function behind an HTTP API, and a private deployment that uses it and runs reviewed applies, the same pattern as its S3/CloudFront site module. This repository describes what the service needs in the [deployment contract](../../docs/DEPLOYMENT.md). In outline:

- **DynamoDB table:** on-demand.
- **Lambda function:**
  - Go, `provided.al2023`, arm64, 128 MB.
  - No VPC.
  - 7-day log retention.
- **IAM role,** least privilege:
  - read and write on the table only
  - `ssm:GetParameter` on the two key parameters only
  - writing its own logs
- **HTTP API:**
  - one stage, with default throttling, and route limits on `GET /v1/challenges`, `POST /v1/players` and `POST /v1/sessions`
  - a JWT authorizer on every route that needs an access token
- **Static files:** the OpenID configuration and JWKS files on S3 behind CloudFront, using Project Hosting's private S3/CloudFront pattern.
- **Key parameters:** created by an operator, not by Terraform.

Idle cost: nothing beyond pennies of storage and logs. There are no KMS customer keys, Secrets Manager secrets, NAT gateways or load balancers.

## Flood resistance

Goal: a flood of requests should cost the attacker more than it costs the service, and the service's total spend stays bounded until the budget cutoff acts.

### Rules

1. **Reject in order of cost.** Each request passes the cheapest checks first: API Gateway's JWT authorizer on routes that need an access token, then API Gateway throttling, then size and format checks in the function, then signature or proof-of-work checks, and only then the database. The authorizer acting before throttling was observed on the development deployment.
2. **No unauthenticated database work without client work.** Any route without an access token either needs a proof of work or carries a token the function can check cryptographically before touching the database.
3. **Reads that anyone can make are static files** on CloudFront, never function calls.
4. **Bounded work per request.** Small request bodies (the function rejects anything over 4 KB before parsing), no unbounded queries, and fixed-size responses.
5. **Bounded total spend.** Throttling caps the request rate, which caps the worst-case daily cost; the budget cutoff ends a long attack. One gap is open: throttling does not limit requests the authorizer rejects. If API Gateway bills them, a flood of bad tokens is bounded only by its account-wide limit. See the deployment contract's [open questions](../../docs/DEPLOYMENT.md#open-questions).

### Guest creation: proof of work

Creating a guest is the only unauthenticated write, so the client pays for it with computation, on a challenge it cannot solve in advance.

1. The client calls `GET /v1/challenges`. The function returns a challenge, `<expiry>.<D>.<random>.<tag>`, and the difficulty D. The random part is 16 fresh bytes; the expiry is 2 minutes ahead in Unix seconds; the tag is an HMAC of the other three fields under a server key. Nothing is stored.
2. The client finds a `nonce` (an unsigned 64-bit integer) such that `SHA-256(challenge || nonce as 8 big-endian bytes)` starts with at least D zero bits.
3. The client sends `POST /v1/players {"challenge": "...", "nonce": ...}`. The function checks, cheapest first: the tag, the expiry, that D is not below the current setting, then one SHA-256 hash.

- **No precomputation:** the challenge is unpredictable and expires in 2 minutes, so solutions cannot be prepared ahead of time or stockpiled.
- **No stored state:** the HMAC tag proves the server issued the challenge, so the server keeps no list of open challenges.
- **Replay:** the player ID is derived from the challenge's random part, and the conditional write refuses an existing ID. A solved challenge creates at most one player.
- **No clock dependence:** the server sets and checks the expiry, so a handheld's wrong clock does not matter.
- **Issuing challenges is cheap but not free:** each one is a function call with no database work. The route has its own throttle limit.
- **Difficulty:** D is a setting, returned with each challenge. Aim for about 1–3 seconds on the slowest supported handheld. It is paid once per device, at first launch, and can be raised during an attack without changing clients.
- **Limits:** attackers with GPUs solve SHA-256 puzzles far faster than a handheld. Proof of work raises the cost of mass sign-ups; it does not stop a determined attacker, so route throttling stays in place.
- **Why it matters elsewhere:** because guests cost work, per-identity limits and bans in other services (such as server registration) carry real weight.

Related approaches considered:

- **A secret shared by client and server** (for example, a checksum of a range in a data block only the game has) proves the request came from the game, not that work was done. The secret ships in every copy of the client and can be extracted, and with open-source clients it is public. It is not used.
- **Memory-bound puzzles** make the client walk randomly through a large table both sides know. The table need not be secret; the work is the memory access, which varies less between a handheld and a GPU than raw hashing. Server checks stay cheap. Revisit if GPU-driven sign-ups appear.
- **Prior art:** server-issued client puzzles were proposed for network flooding defense in the late 1990s. Current tools such as ALTCHA and Anubis use the same pattern: a signed, stateless challenge plus a SHA-256 work target.

### Other routes

- **Routes with an access token:** API Gateway's JWT authorizer rejects missing, forged and expired tokens before Lambda runs.
- **`POST /v1/sessions`:** the refresh token's HMAC tag rejects forgeries before any database read. A valid token costs one read. The "last used" time is written at most once a day per token, not on every refresh.
- **Static files** (JWKS, OpenID configuration, later leaderboards) are served and cached by CloudFront.
- **Network-level floods** are absorbed by AWS Shield Standard, which is automatic and free. Application-level floods are what these rules handle.

### Worst-case cost

Pick throttle limits so a full day at the limit stays well under the monthly cap:

```
worst-case daily cost ≈ throttle rate × 86,400 × cost per request
```

At 20 requests per second, about 1.7 million requests a day reach API Gateway. Most are rejected before Lambda or the database. Check current API Gateway and Lambda prices, and test whether throttled and authorizer-rejected requests are billed: AWS's pricing pages do not say clearly.

The throttle rate in the formula is the sum the stage can actually let through. If the stage default applies to each route separately, that is the sum over every route, not the stage default alone. Requests the authorizer rejects are not throttled at all. See the deployment contract's [HTTP API](../../docs/DEPLOYMENT.md#http-api) section.

### Later options, if attacked

- Raise the proof-of-work difficulty.
- Put CloudFront in front of the API so AWS WAF can be attached. AWS WAF cannot be attached to an HTTP API directly.
- Lower throttle limits, or turn the API off with the budget-cutoff mechanism.

Raising the difficulty is an operational change: the function re-reads it from an SSM parameter at most once a minute, with no deployment. Lowering throttles is an operational change too, through the host's operator command; see the deployment contract's [operational settings](../../docs/DEPLOYMENT.md#operational-settings).

## Privacy

- **Never log tokens.** Request logs carry IP addresses, so keep them for 7 days only.
- **Delete is real deletion**, not a flag.

## Testing

- **Unit tests** for tokens, proof-of-work checks, display-name rules and handlers, using the in-memory store.
- **Rejection-order tests:** each kind of bad request is refused before the costly step it would otherwise reach (for example, a forged refresh token causes no database read).
- **Store tests** against DynamoDB Local, optional on a workstation.
- **End to end:** run the command-line client against the local server, then against the development deployment.

## Done when

1. Unit tests pass, and the local server and client complete create → me → refresh → rename → delete.
2. Project Hosting has reviewed and applied its Terraform for a development environment, following the [deployment contract](../../docs/DEPLOYMENT.md).
3. The client completes the same flow against the development deployment.
4. After the test, the account shows no idle charges from these resources beyond storage and logs.
5. Requests with missing or forged tokens are rejected without invoking the function, confirmed in the function's invocation metrics.

Results on the development deployment (2026-12-10):

- The client created a guest player (proof of work at difficulty 16 took milliseconds), then me, refresh, rename, a refused rename (`400` from the function) and delete all succeeded.
- Missing, garbage and forged tokens (a well-formed RS256 token with a fake signature) got `401` from API Gateway. An unknown path and an unknown method got `404` from API Gateway.
- The function ran 8 times, exactly the client's 8 requests, with no errors. None of the 6 bad requests reached it. API Gateway's request count included the four `401`s but not the two `404`s.

## For Pocket Lab, later

The game stores the refresh token in its save directory and keeps the access token in memory. It refreshes when the access token is about to expire or a request returns `401`. Making HTTPS requests from the C++ client is Pocket Lab's decision.
