# First slice: guest login

The first working service: players get a guest identity and tokens, and can read, rename and delete their own player record. Nothing else depends on it yet, so it can be built, tested and deployed on its own.

Status: proposed design. Not built.

## Why this first

Every other service needs login. The Time to Spare leaderboard was the other candidate, but the game's score does not exist yet (its time bank is unbuilt). Guest login is small, useful on its own, and exercises the whole stack: Go on Lambda, the HTTP API, DynamoDB, signing keys, Terraform and tests.

## In scope

- Create a guest player with a generated display name.
- Exchange a refresh token for a short-lived access token.
- Read your own player record, change your display name, and delete your player.
- Publish the public keys that verify access tokens.
- A local development server, automated tests, and a small command-line client that exercises the whole flow.
- A Terraform module describing the AWS resources, for Project Hosting to deploy to a development environment.

## Out of scope

Google and Facebook linking, device pairing, leaderboards, server registration, a custom domain, CI/CD, and budget-cutoff integration. The cutoff integration is required before real players use the service; until then the development deployment runs with tight throttling.

## API

All routes are under `/v1`, take and return JSON, and use HTTPS. Errors look like `{"error": {"code": "invalid_token", "message": "..."}}` with a matching HTTP status.

| Route | Auth | Purpose |
|---|---|---|
| `POST /v1/players` | none | Create a guest. Returns player ID, display name, refresh token, access token and its lifetime. `201` |
| `POST /v1/sessions` | refresh token in body | Returns a new access token. `401` if the refresh token is unknown or revoked |
| `GET /v1/me` | access token | Returns player ID, display name and creation time |
| `PUT /v1/me/display-name` | access token | Changes the display name. `400` if it breaks the rules below |
| `DELETE /v1/me` | access token | Deletes the player and all its refresh tokens. `204` |
| `GET /.well-known/jwks.json` | none | Public keys for verifying access tokens |

Example:

```
POST /v1/players
→ 201 {"player_id": "p_7k2...", "display_name": "Pilot 4821",
       "refresh_token": "p_7k2....r_9fd....<secret>",
       "access_token": "eyJ...", "expires_in": 900}
```

## Tokens

**Access token:** a JWT signed with Ed25519, valid for 15 minutes.

- Claims: `iss` (the service), `aud` (`game-services`), `sub` (player ID), `iat`, `exp`. The header carries `kid`, the signing key's ID.
- No display name or other personal data in the token.
- Asymmetric signing means anything holding the public key can check tokens without calling the service. That matters later, when game servers check join tickets.

**Refresh token:** `<player ID>.<token ID>.<secret>`, where the secret is 32 random bytes, base64url-encoded.

- The service stores only the SHA-256 hash of the secret, and compares in constant time. A slow password hash is unnecessary because the secret is random, not chosen by a person.
- Embedding the player and token IDs lets the service find the record with one read and no index.
- Valid until revoked. No expiry and no rotation in this slice. For a guest, the refresh token is the whole identity, and a rotation that fails mid-way (the client never receives the new token) would lose the identity permanently. Rotation can come with account linking, when a lost token is recoverable.

**Signing keys:**

- The Ed25519 private key is stored in SSM Parameter Store as a SecureString, using the AWS-managed key, so there is no monthly charge.
- An operator generates it once, outside Terraform, so the private key never enters Terraform state. Terraform references only the parameter name.
- The function loads the key at cold start.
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
- Banning sets the status, which makes `POST /v1/sessions` refuse new access tokens. Existing access tokens run out within 15 minutes.
- IDs are 128 random bits, base32-encoded, with a type prefix: `p_` for players, `r_` for refresh tokens.

## Code layout

One Go module. Handlers are ordinary `net/http` handlers, so the same code runs on Lambda and as a local server.

```
go.mod
cmd/api/        Lambda entry point: adapts API Gateway events to net/http
cmd/local/      local HTTP server with an in-memory store
cmd/gsclient/   command-line client: create, me, refresh, rename, delete
internal/httpapi/  routes, request parsing, error responses
internal/login/    player and token logic
internal/tokens/   JWT signing and verification, key loading
internal/store/    storage interface, DynamoDB and in-memory versions
deploy/terraform/  module describing the AWS resources
```

Proposed dependencies, for approval before adding:

- `github.com/aws/aws-lambda-go`
- AWS SDK for Go v2: DynamoDB and SSM clients
- `github.com/golang-jwt/jwt/v5`

Everything else, including Ed25519, comes from the Go standard library.

## AWS resources

The Terraform module in this repository describes the resources without any account details. Project Hosting's private configuration uses the module and runs reviewed applies, the same pattern as its S3/CloudFront site module.

- **DynamoDB table:** on-demand.
- **Lambda function:**
  - Go, `provided.al2023`, arm64, 128 MB.
  - No VPC.
  - 7-day log retention.
- **IAM role,** least privilege:
  - read and write on the table only
  - `ssm:GetParameter` on the signing-key parameter only
  - writing its own logs
- **HTTP API:**
  - one stage, with default throttling
  - a much lower route limit on `POST /v1/players`, which is unauthenticated and writes to the database
- **Signing-key parameter:** created by an operator, not by Terraform.

Idle cost: nothing beyond pennies of storage and logs. There are no KMS customer keys, Secrets Manager secrets, NAT gateways or load balancers.

## Abuse and privacy

- **Guest creation is unauthenticated,** so its route limit is the main protection against mass sign-ups. Further measures, such as per-IP limits in the function, can come later if needed.
- **Never log tokens.** Request logs carry IP addresses, so keep them for 7 days only.
- **Delete is real deletion**, not a flag.

## Testing

- **Unit tests** for tokens, display-name rules and handlers, using the in-memory store.
- **Store tests** against DynamoDB Local, optional on a workstation.
- **End to end:** run the command-line client against the local server, then against the development deployment.

## Done when

1. Unit tests pass, and the local server and client complete create → me → refresh → rename → delete.
2. Project Hosting has reviewed and applied the Terraform plan for a development environment.
3. The client completes the same flow against the development deployment.
4. After the test, the account shows no idle charges from these resources beyond storage and logs.

## For Pocket Lab, later

The game stores the refresh token in its save directory and keeps the access token in memory. It refreshes when the access token is about to expire or a request returns `401`. Making HTTPS requests from the C++ client is Pocket Lab's decision.
