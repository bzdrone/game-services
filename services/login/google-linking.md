# Slice: Google account linking

A guest player links a Google account, so the identity survives a lost device and can be signed into again on a new computer. This is the plan for building it; the reasons and alternatives are in the [README](README.md#account-linking-with-google-and-facebook-later), and the situations it serves are in [use cases](use-cases.md).

Status: proposed, not built.

## Decisions (2026-12-12)

- **Guests can post, and linking is optional.** Nothing changes for a player who never links.
- **Google first;** Facebook follows later with the same data model.
- **Windows signs in through a loopback redirect.** The game opens the system browser and receives Google's reply on `127.0.0.1`, as Google's guide for desktop apps describes. Handhelds keep copying credentials from a computer; device pairing is deferred.
- **The game trades Google's code for the ID token,** using PKCE. The service never holds a Google secret. It checks the ID token instead.
- **Signing in with a Google account that is already linked switches the device to that player.** Nothing merges. The device's own guest is left as it was.
- **A linked player's refresh tokens expire when unused,** and each use pushes the expiry back. Tokens are not replaced on use while handhelds share a computer's token. Guest tokens still never expire.
- **The privacy policy and a short homepage are published on the issuer's host,** beside the issuer files. Game Services owns their text; Project Hosting publishes them.

## Why now

Linking changes what the takedown and privacy features have to do (see [use cases](use-cases.md)). A linked player recovers a lost identity without the operator (UC1), a ban can follow the Google account (UC2), and the Google account ID is new personal data the privacy policy must cover (UC3). Building linking first lets those features assume it.

## In scope

- Link a Google account to the signed-in player.
- Sign in on another computer with a linked Google account, getting a refresh token for the linked player.
- Show whether the player is linked in `GET /v1/me`.
- Delete the link when the player is deleted.
- Idle expiry for linked players' refresh tokens.
- The privacy policy and homepage as static pages, and the Google Cloud setup they need.
- Tests with a fake Google issuer, and `gsclient` support for linking with a supplied ID token.

## Out of scope

Facebook, device pairing, unlinking, linking a second Google account, a ban that follows the Google account after the player is deleted, operator tools, and replacing refresh tokens on use. These are deferred; see [open questions](#open-questions).

## The flow

```
game                         system browser / Google              service
 | POST /v1/me/link-nonces ------------------------------------------> |
 | <------------------------------------------ nonce, Google client ID |
 | listen on 127.0.0.1:<random port>                                    |
 | open accounts.google.com/o/oauth2/v2/auth ---> |                     |
 |   (client ID, redirect, scope openid,          | player signs in     |
 |    PKCE challenge, state, nonce)               |                     |
 | <--- GET 127.0.0.1:<port>/?code=...&state=...  |                     |
 | POST oauth2.googleapis.com/token ------------> |                     |
 |   (code, PKCE verifier, redirect, client ID)   |                     |
 | <------------------------------- id_token ---- |                     |
 | POST /v1/me/links/google (id_token, nonce) -----------------------> |
 | <------------------------------------ linked, or switched + tokens  |
```

1. The signed-in game asks the service for a link nonce. The nonce is stateless, like a proof-of-work challenge: random bytes, the player ID and an expiry of 10 minutes, signed with the existing HMAC key (`tokens.MAC`). The response also carries the Google client ID, so the game needs no Google settings of its own.
2. The game listens on `127.0.0.1` on a random free port, then opens the system browser (never an embedded web view, which Google refuses) at Google's authorization endpoint with: the client ID; `redirect_uri` `http://127.0.0.1:<port>`; `response_type=code`; `scope=openid`; a PKCE `code_challenge` (S256); a random `state`; and the nonce.
3. Google redirects the browser to the loopback address with `code` and `state`. The game checks `state`, shows a page saying the browser tab can be closed, and stops listening.
4. The game posts the code, the PKCE verifier, the same `redirect_uri` and the client ID to Google's token endpoint, and gets an `id_token`. Desktop clients are public clients, so no client secret is needed.
5. The game sends the ID token and the nonce to the service.

The game times out after a few minutes if the browser never returns, and the player can cancel.

## API

| Route | Auth | Purpose |
|---|---|---|
| `POST /v1/me/link-nonces` | access token | Returns `{"nonce": "...", "google_client_id": "...", "expires_in": 600}`. Stores nothing |
| `POST /v1/me/links/google` | access token | Body `{"id_token": "...", "nonce": "..."}`. Links, or switches to the linked player; see below |
| `GET /v1/me` | access token | Gains `"linked": ["google"]` (empty for a guest) |

Outcomes of `POST /v1/me/links/google`:

| Situation | Response |
|---|---|
| The Google account is not linked, and the caller is not linked | Link them. `200 {"result": "linked"}` |
| The Google account is already linked to the caller | Nothing to do. `200 {"result": "linked"}` |
| The Google account is linked to another player | Issue a refresh token for that player. `200 {"result": "switched", "player_id", "display_name", "refresh_token", "access_token", "expires_in"}`. The caller's guest is unchanged |
| The caller is already linked to a different Google account | `409 already_linked` (unlinking is deferred) |
| The ID token or nonce fails a check | `401 invalid_link` |

### Checking the ID token

The service checks, in order of cost:

1. The nonce: its signature, its expiry, and that its player ID is the caller's.
2. The ID token's signature, with Google's published keys (`https://www.googleapis.com/oauth2/v3/certs`, found through Google's discovery document). Keys are cached in memory for as long as Google's `Cache-Control` allows, and fetched again for an unknown `kid`.
3. Its claims: `iss` is `https://accounts.google.com` or `accounts.google.com`; `aud` is the configured client ID; `azp`, if present, is the client ID too; `exp` has not passed; `nonce` equals the nonce sent.
4. The Google account ID is the `sub` claim, which Google never reuses or changes. Email and name are never read or stored.

Verification uses `golang-jwt/jwt/v5`, which the service already uses, and the standard library to read Google's key set. No new dependency.

A nonce can be replayed within its 10 minutes, but only by the same player and only for the same result. Linking is idempotent, and a replayed switch only issues another refresh token to someone already holding that player's guest token and Google's ID token.

## Data

Two new items in the login table, written in one transaction:

| Item | `pk` | `sk` | Attributes |
|---|---|---|---|
| Link lookup | `GOOGLE#<sub>` | `LINK` | player ID, linked at |
| Player's link | `PLAYER#<player ID>` | `LINK#google` | Google `sub`, linked at |

- The lookup is written with a condition that it does not exist, so one Google account links to one player. The player's link is written with the same kind of condition, so a player links one Google account.
- Deleting a player already queries its partition and deletes every item. It also deletes the lookup named by the player's link.
- **Idle expiry:** refresh token items gain `expires_at`. Linking sets it on all the player's tokens, and a switch sets it on the new token. `POST /v1/sessions` refuses a token past `expires_at`, and pushes it back on use, writing at most once a day per token to limit writes. Suggested idle period: 90 days. Guest tokens have no `expires_at`.

## Deployment changes

For the [deployment contract](../../docs/DEPLOYMENT.md), once the plan is accepted:

- Two new routes behind the JWT authorizer, each with its own throttle.
- A new setting `GOOGLE_CLIENT_ID`. It is public, so it can be an environment variable.
- The function makes outbound HTTPS requests to Google's key set. A function outside a VPC can, so nothing changes unless the function moves into one.
- Two static pages on the issuer's host: `/privacy` and `/` (a short homepage naming the service and linking the policy).
- Google Cloud, set up by the operator: a project; an OAuth client of type **Desktop app**; and the consent screen's branding (name, homepage, privacy policy). Google may ask to verify the host's domain, through a DNS record Project Hosting adds.

## Flood resistance

- Both routes need an access token, so API Gateway's authorizer rejects anonymous requests before the function runs.
- The nonce route does no storage work.
- The link route checks the nonce first, then the signature against cached keys, and reads or writes the database only after both pass.
- Fetching Google's keys is the only new outbound call, and it is cached; a burst of tokens with unknown `kid` values triggers at most one fetch at a time.

## Privacy

- New personal data: the Google account ID (`sub`), linked to the player ID. Nothing else from Google is stored.
- The [privacy policy](#deployment-changes) states what is stored and published, the Google account ID, deletion, and how to ask for removal ([UC3](use-cases.md#uc3-a-players-privacy)). It is required before the Google client is published beyond test users.
- Deleting a player removes the link and the lookup.

## Testing

- Unit tests with a fake Google issuer: a local key pair and key set, tokens with wrong `iss`, `aud`, `azp`, `nonce`, expiry and signature, an unknown `kid`, and a key rotation.
- Handler tests for every outcome in the table above, including the two conditional writes racing.
- `gsclient link-google --id-token TOKEN` and `gsclient link-nonce`, so the service side can be tested with a token obtained by hand.
- End to end on the development deployment with a Google test user, with the OAuth client in testing mode. One check Google's guide does not settle: that a Desktop app client accepts a loopback redirect on any port without registering it.

## Done when

1. Unit and handler tests pass, including the race detector.
2. A test player links a Google test account, deletes its credential file, signs in again on the same computer with Google, and is back as the same player with the same scores.
3. Deleting a linked player removes both link items.
4. A linked token unused past the idle period is refused; a used one keeps working.
5. The privacy policy and homepage are served on the issuer's host, and the consent screen shows them.

## For Pocket Lab

- The `ONLINE` screen gains **LINK GOOGLE** for a guest and **SIGN IN WITH GOOGLE** for a new computer; both run the same flow. Signing in with an account linked elsewhere replaces the device's credential, after deleting the device's guest if it has no scores, or asking the player if it does.
- The Windows build needs: opening the system browser, a one-shot HTTP listener on `127.0.0.1`, HTTPS to Google's token endpoint (libcurl is already there), SHA-256 for PKCE (already there), base64url and random bytes. These stay behind Pocket Lab's `Platform` interface.
- Handhelds are unchanged: they copy the computer's credential file. A copied linked token expires only if no device uses it.

## Open questions

Deferred on 2026-12-12:

- **Unlinking:** can a player unlink, and does it need a fresh Google sign-in?
- **Device pairing** as the sign-in flow everywhere (see the [README](README.md#open-questions)).
- **A ban that follows the Google account** after the player is deleted, which means keeping the Google account ID, or a hash of it, after deletion.
- **A second Google account** on the same player.
- **Replacing refresh tokens on use,** once each device has its own token.
