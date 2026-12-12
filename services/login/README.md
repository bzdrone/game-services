# Identity and login

Gives players an identity and issues the tokens the other services use.

No implementation or API exists yet. Everything below is a proposed rough design, not built behavior.

## Goals

- Players never type anything to get started. A handheld has no comfortable keyboard and often no browser.
- Other services (leaderboards, server registration and search) identify players by a stable player ID and accept short-lived access tokens.
- Store as little player information as possible.
- Cost nothing while idle (see the [shared design](../../README.md#proposed-shared-design)).

## Guest identity (first version)

The detailed design for building this is the [first slice](first-slice.md).

1. On first launch the game calls `POST /v1/players`. The service creates a random player ID and a long-lived refresh token, stores only a hash of the token, and returns both. The game saves them locally.
2. The game calls `POST /v1/sessions` with the refresh token to get an access token valid for about 15 minutes. It repeats this as needed.
3. Other services accept the access token as a bearer token and read the player ID from it.

- **Access tokens** are signed with a key kept in SSM Parameter Store (standard tier, no monthly charge). KMS and Secrets Manager were avoided because they charge monthly even when idle.
- **Refresh tokens** can be revoked one at a time (for example, a lost device) or for the whole player (for example, a ban).
- **Display name:** short, chosen by the player or generated, and filtered for abuse. It is the only public player detail.

## Limits of guest identity

- Wiping the device or losing the saved token loses the identity, and with it the player's scores and history. There is no recovery until account linking exists.
- One person can create many guests. Per-identity limits slow abuse; they do not stop it.

## Account linking with Google and Facebook (later)

Linking ties a guest player ID to an outside account, so the identity survives a lost device and works across devices. Providers wanted: Google and Meta/Facebook. GitLab was considered and dropped until players ask for it; adding it later would follow the same OpenID Connect flow as Google.

### Decided: guests can post, and linking stays optional (2026-12-12)

Players never have to link an account: a guest can post to public boards, as today, so nobody has to type anything to start. Linking adds recovery, more devices and a ban that follows the outside account. A board can be switched to linked players only, by the operator, if guests abuse it (see the [leaderboards](../leaderboards/README.md#decided-so-far)). The use cases this serves are in [use cases](use-cases.md).

### Decided: Google first (2026-12-12)

Google is the first provider, and Facebook follows. Google uses plain OpenID Connect with only the `openid` scope, so the first link needs no app review and no data-deletion callback. Meta needs both, and a Facebook app in Live mode (see [provider setup](#provider-setup-and-obligations)). The published privacy policy is needed either way.

### Decided: the service handles sign-in itself

Chosen over Amazon Cognito because the cost is low, the supporting code is a standard flow, and it keeps one token system under the service's control. The design is still not built.

The service already issues its own tokens for guests. Linking only needs proof that a player controls an outside account. The service checks proof from each provider (for Google, an ID token the game obtained; for Facebook, an access token) and stores the provider's user ID against the player ID. Players keep using this service's tokens; provider tokens are not kept.

- **Google:** OpenID Connect. Verify the ID token against Google's published keys. Request only `openid`.
- **Facebook:** OAuth 2.0 without standard OpenID Connect on the web. Check the access token with Meta's Graph API and use the app-scoped user ID. Request only `public_profile`.
- **Google, as planned (2026-12-12):** the game runs Google's desktop sign-in itself (system browser, loopback redirect, PKCE, `state`) and sends the service the ID token with a nonce the service issued. The service checks the token against Google's published keys with the JWT library it already uses, and holds no Google secret. See the [Google linking plan](google-linking.md).
- **Facebook, later:** checking a Facebook access token needs the app secret, so that one stays on the service, in SSM Parameter Store as a SecureString (standard tier, no monthly charge).
- **Stored per link:** provider name and provider user ID only. No email, name or profile picture.

### Alternative considered: Amazon Cognito user pool

Cognito supports Google and Facebook as built-in social providers. It hosts the sign-in pages and maintains the security-sensitive code, and Google and Facebook users fall in its free allowance of 10,000 monthly active users per account. Check AWS's pricing page before relying on that figure. (Generic OpenID Connect providers, which GitLab would have been, have only 50 free monthly active users, then about $0.015 each.) It was not chosen as the first approach because:
- **No device-code sign-in.** Cognito has no built-in device authorization grant, so the handheld flow below would be custom either way.
- **Two token systems.** Guests would still use this service's tokens, so Cognito would add a second issuer to validate.

Revisit Cognito if maintaining the sign-in code becomes a burden, or if passwords or multi-factor sign-in are ever needed.

### Handhelds: sign in on a computer, copy the credentials (first approach)

To save effort, handhelds start without their own sign-in flow. The player signs in or links an account on a Windows computer, which has a browser, and copies the resulting credentials file to the handheld (for example, by SD card or USB).

- The computer should create a separate refresh token for the handheld rather than copying its own, so each device can be signed out on its own.
- The credentials file is a bearer credential: anyone holding it can act as the player. Copy it directly between the player's own devices, not through shared folders or chat.
- Device pairing, below, replaces this only if copying files proves too awkward.

### Later: device pairing

The handheld has no browser, so sign-in finishes on a phone or computer, like signing in a TV app:

1. The game, already holding a guest token, calls `POST /v1/link-codes`. The service returns a short user code (such as `WDJB-MJHT`), a web address, and a device code. Both codes expire after about 10 minutes.
2. The game shows the address and code, and optionally a QR code.
3. On a phone, the player opens the page, enters the code, and chooses Google or Facebook. The provider sign-in completes on the service's callback.
4. The service links that provider account to the guest's player ID.
5. The game polls `GET /v1/link-codes/{device_code}` until the link completes or the code expires.

Signing in on a new device uses the same pairing, except the provider account selects an existing player and the new device receives a refresh token for it.

- **Already linked elsewhere:** if the provider account is already linked to a different player, nothing merges automatically. The player chooses which identity to keep.
- **Web page:** a small sign-in page on S3/CloudFront, with an HTTPS domain for callback URLs. Project Hosting already runs this pattern.
- **Code guessing:** limit attempts per code and per source, and keep codes short-lived.

### Provider setup and obligations

- **Google:** OAuth client and consent screen in Google Cloud. Basic sign-in scopes should not need Google's security review, but branding verification may apply.
- **Meta:** a Facebook app in Live mode, a public privacy policy, and a data-deletion callback or instructions. Permissions beyond `public_profile` need Meta's app review.
- **Both:** a published privacy policy, and registered callback URLs on the service's domain.

## Privacy

- No email address, real name, or contact details for guests.
- Keep request logs short-lived. Treat IP addresses seen by the API as personal data.
- Provide a way to delete a player and their data, including leaderboard entries and registered servers.

## Requested: account takedown

Pocket Lab asked on 2026-12-12 for a way to take a player down before real players use the service. Today only the player can delete themselves, with `DELETE /v1/me`, which also removes their leaderboard entries. That needs the player's credentials. The [use cases](use-cases.md) set out what else is needed: a player who lost their credential file (UC1), stopping an abusive player (UC2), and players' privacy (UC3).

Proposed operator actions, by player ID unless noted:

| Action | Effect | Use cases |
|---|---|---|
| Delete a player | The same work as `DELETE /v1/me`, without the player's token: the player, its refresh tokens and its board entries, then republish the affected boards | UC1, UC3 |
| Revoke a player's tokens | Delete every refresh token, so a found credential file stops working; the player remains | UC1 |
| Ban a player | Set the status to `banned` (see [Data](first-slice.md#data)), delete the refresh tokens and remove the board entries. Posting refuses a banned player at once | UC2 |
| Unban a player | Restore the status; removed entries stay removed | UC2 |
| Remove one board entry | For a single implausible score, without touching the player | UC2 |
| Reset a display name | Replace it with a generated name | UC2, UC3 |
| Restrict a board to linked players | By board: stop new guest posts; existing entries stay until removed. Needs account linking | UC2 |

Proposed shape: a command-line operator tool (like `gsclient`) that runs with the operator's own cloud credentials and calls the same storage and board-file code as the handlers. Nothing is added to the public API, so there is no administrator credential to leak or guess. The deployment contract would list the extra permissions the operator needs, for Project Hosting to grant. Each action is written to an operator log, kept privately, with the date, player ID, action and reason.

The use cases also need a published contact, a privacy notice, a rule for requests nobody can prove, a banned-player error the game can show, and renames that update board entries at once. Their open questions are in [use cases](use-cases.md#open-questions).

## Other blockers to public use

Found during Pocket Lab's public-release review on 2026-12-12. Each belongs here or in Project Hosting, as marked.

- **Cost check (Project Hosting).** The deployment is limited to test players until its bill has been checked. The budget cutoff turns the API off but not the CloudFront distributions for board files and the token issuer, so public traffic to those has no automatic stop.
- **A deployment for real players.** The development deployment may be reset. Real players need a deployment, or a stated promise, under which their entries are not wiped.
- **Frozen rulesets.** Released rulesets must stop changing before strangers post scores; this depends on the [development rulesets](../leaderboards/README.md#requested-development-rulesets) decision.
- **Score integrity.** Anyone with a guest token can post the maximum score. Either accept that for early boards, relying on the takedown actions above, or add plausibility checks first.
- **A privacy notice players can read,** and a contact for requests; see [UC3](use-cases.md#uc3-a-players-privacy).
- **A separate handheld token.** Pocket Lab copies a computer's refresh token to the handheld, so the two cannot be signed out separately. It asked for an authenticated route that issues a second refresh token, as [above](#handhelds-sign-in-on-a-computer-copy-the-credentials-first-approach), before real players.

## Open questions

- Which domain hosts the sign-in page and callback URLs?
- Deferred (2026-12-12): unlinking, a second Google account, and a ban that follows a Google account after deletion; see the [Google linking plan](google-linking.md#open-questions).
- Deferred (2026-12-12): should device pairing be the sign-in flow on every device, including Windows, so each device gets its own refresh token and copying credentials is retired? Until decided, the [handheld approach](#handhelds-sign-in-on-a-computer-copy-the-credentials-first-approach) stands.
- Should display names be unique or just labels?
- How long should refresh tokens last, and should unused guests expire?
- Account takedown and privacy questions are in [use cases](use-cases.md#open-questions).
