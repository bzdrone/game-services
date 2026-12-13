# Login use cases

Situations the login and leaderboard services must handle, and the features each one asks for. Features are justified here before they are designed in the [README](README.md) or a slice. Google account linking is taken as given: it is [planned](google-linking.md), and it changes what the other features need to do. Each case says who is involved and when, what they need, what works today, and what it asks of the service.

"Operator" means the person running the deployment. "Player ID" is the opaque ID the service generates, which public boards show beside the display name.

## UC1. A player loses their credential file

**Who and when.** A guest player whose saved credentials are gone: the computer was wiped or replaced, the game's save folder was deleted, or a handheld's SD card was lost or reformatted. For a guest, the refresh token in that file is the whole identity.

**What they need.**

1. Keep playing. They can create a new guest at once; their old scores stay on the boards under the old player.
2. Get the old identity back. For a guest this is impossible by design: nothing else proves who they are.
3. Remove the old player, for example so their old name and scores leave the boards. They cannot call `DELETE /v1/me` without the file.
4. Have known this beforehand, so losing the file is not a surprise.

**Variant: someone else has the file.** A lost SD card or a shared computer means another person holds a working credential. Refresh tokens are valid until revoked, so that person can play and post as the player indefinitely. The player needs every refresh token revoked without having the file themselves.

**What works today.** Need 1 only. Pocket Lab's README and the in-game screen warn that the file is the whole identity.

**What it asks of the service.**

- An operator action to **delete a player by player ID**, without the player's token (need 3).
- An operator action to **revoke all of a player's refresh tokens** without deleting them (the variant), so the real player can still ask for deletion later.
- A **rule for unproven requests**: the person asking can name a player ID from a public board but cannot prove they own it. See [open questions](#open-questions).
- A **contact** where the request can be made.
- **Account linking** answers need 2 for a linked player, who signs in again with Google and is back as the same player ([Google linking plan](google-linking.md)). The operator actions above are for players who never linked. Signing out other devices themselves needs a later "my devices" route.

## UC2. Stopping an abusive player (ban)

**Who and when.** The operator, when a player abuses a shared space. Examples:

- posting impossible scores, which the service cannot reject yet because results are not verified (see [score integrity](../leaderboards/README.md#score-integrity));
- choosing an offensive display name that the blocklist missed;
- repeating either after a first removal.

**Not abuse.** A game bug that posts wrong scores, or a name that is merely unwelcome, calls for removing the entries or resetting the name, not a ban.

**What the operator needs.**

1. Stop the player at once: no new posts and no new access tokens.
2. Remove what they published: their board entries, and their name from the boards.
3. Fix a single problem without punishing the player: remove one entry, or reset the name to a generated one.
4. Record what was done and why, in case the player asks or the same thing happens again.
5. Undo a mistake.

**Limit.** Creating a guest costs only a proof of work, so a banned guest can start again as a new player. A ban stops one player, not one person. Guests can still post (decided 2026-12-12), so two things back it up: a ban on a linked player follows the outside account, and the operator can switch a board to linked players only if guests keep abusing it. Until linking exists, throttling and the proof of work limit how fast a person can come back.

**What works today.** Nothing. The player record already has a `status` field for `banned`, and the [first slice](first-slice.md#data) describes what a ban would do.

**What it asks of the service.**

- **Ban a player by player ID:** set the status to `banned`, delete the refresh tokens, and remove the player's board entries. Posting a result already reads the player's record, so it should refuse a banned player at once rather than when the access token expires (up to 15 minutes later).
- **Unban,** which restores the status only; entries removed by the ban stay removed.
- **Remove one board entry** and **reset a display name,** each without banning (need 3).
- A clear **error for a banned player,** so the game can tell them rather than failing silently.
- A **per-board switch to linked players only,** for when guest abuse outpaces bans. It stops new guest posts; existing entries stay until removed.
- An **operator log** of each action, with the date, player ID, action and reason, kept privately and not in this repository.
- Some **record of what a player did.** The API keeps no access logs today, so a takedown rests only on what is published. Any logs must be short-lived (see UC3).

## UC3. A player's privacy

**Who and when.** Any player, at any time, and the operator answering them. Players may be children, so the service collects no real names, emails or contact details from guests.

**What they need.**

1. **Know what is stored and published** before signing in: the generated or chosen display name, the player ID, best scores and their finish dates are public; refresh-token hashes and any logs are private.
2. **Delete their data.** With the file: `DELETE /v1/me`, which removes the player, the tokens and the board entries, then republishes the boards. Without the file: a request, as in UC1.
3. **Take back a name.** A player who typed their real name as their display name can rename, but the old name stays on boards until their next new best (see the leaderboards' [open questions](../leaderboards/README.md#open-questions)), and an operator name reset has the same delay.
4. **Know how fast removal happens.** Published board files are cached for 60 seconds, so a deleted entry disappears within about a minute of republishing. Copies others made of a public board cannot be recalled; the notice should say so.
5. **Have requests answered** within a stated time, and know where to send them.

**What works today.** Need 2 with the file. Deletion has been tested end to end on the development deployment. There is no notice, no contact and no deletion without the file.

**What it asks of the service.**

- A **privacy notice** players can read, covering needs 1, 4 and 5, published where the game can link to it.
- A **rename that updates the player's board entries at once,** so taking back a name works (need 3).
- **Deletion and name reset by request,** the operator actions of UC1 and UC2.
- **Short retention** for any request logs added for UC2, since IP addresses are personal data, and inclusion of those logs in deletions.
- Possibly a way to **leave the public boards but keep playing,** for a player who wants neither deletion nor publicity. See [open questions](#open-questions).

## Decided: contact and response time (2026-12-12)

Requests go to `privacy@battlestuffsgv.net`, an address on the service's domain forwarded to the operator, and are answered within 30 days. The [privacy policy](../../site/login/privacy.html) publishes both. The address must deliver mail before the policy is published.

## Open questions

- Should an operator delete a player on any request that names a player ID, given that guests are pseudonymous and a deletion only loses scores? Should revoking tokens or banning need more proof?
- Should a player be able to hide from public boards without deleting their player?
- Does a ban need an expiry, or only manual unbanning?
