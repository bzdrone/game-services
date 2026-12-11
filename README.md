# Game Services

A project for online services used by games. Pocket Lab is a potential first client, but Game Services is a separate project intended to be usable by other games too.

This is a rough design, not an implementation. Early brainstorming chose AWS, scale-to-zero serverless hosting and Go, and sketched login, server registration and search, and leaderboards. No API contract has been finalized.

## Service ideas

- **Identity and login:** give players identities and a way to sign in. Guest access and account linking are possibilities to evaluate.
- **Server browser:** let players discover available game servers and obtain the information needed to join them.
- **Leaderboards:** record and display scores or rankings, with rules appropriate to each game.
- **Scheduled matchmaking:** help players opt in to playing at an agreed future time, like scheduling a meeting. This is distinct from immediate matchmaking or asynchronous turn-based gameplay. Players could express interest or availability, receive a proposed session, and choose whether to join; the precise flow remains to be designed.
- **Later possibilities:** immediate matchmaking, lobbies, player profiles and statistics.

These are candidate capabilities, not a promise to build them all in the first release. Notes for each:

- [Identity and login](services/login/README.md): proposed rough design
- [Server browser](services/server-browser/README.md): proposed rough design
- [Leaderboards](services/leaderboards/README.md): proposed rough design
- [Scheduled matchmaking](services/scheduled-matchmaking/README.md): placeholder

## Proposed shared design

Nothing below is built or deployed.

- **Cost follows use.** Nothing runs while no one is playing: no servers, NAT gateways, load balancers or database instances. The first request after idle wakes the service.
- **One API.** An API Gateway HTTP API in front of one Go Lambda function that handles every route. One shared function means fewer cold starts at low traffic. Routes are versioned (`/v1/...`).
- **Storage:** one DynamoDB on-demand table per service. Published read-only views, such as leaderboard top-N, are JSON files on S3 behind CloudFront.
- **Identity:** the [login service](services/login/README.md) issues guest identities and short-lived access tokens. The other services require those tokens.
- **Limits:** throttling on the API stage is the main abuse limit. Project Hosting's account-wide budget cutoff would turn the API off too; see [Leaderboards](services/leaderboards/README.md#budget-cutoff-proposed).
- **Hosting:** AWS with Terraform, owned by Project Hosting. A hosting request will follow once this design settles.

Proposed order:

1. Guest login and the Time to Spare leaderboard (the game already exists).
2. Server registration and search, when a multiplayer Pocket Lab game needs them.
3. Scheduled matchmaking, building on player identities and the server list.

## Boundaries

- Game Services owns its service behavior, API and data design.
- Pocket Lab remains a separate game and potential client; integration requires an agreed interface.
- Project Hosting owns its deployment targets and infrastructure. Coordinate deployment separately; no deployment is configured here.
- This repository aims for public release, though that is not yet decided. Private working notes live in a separate, git-ignored `local/` repository; see [AGENTS.md](AGENTS.md). Do not publish, deploy, or push without explicit approval and the required review. Do not put credentials, personal player data, or production configuration in the repository.

## Initial design questions

- Who can create a scheduled session: a player, a game, or the service? Is it public, invite-only, or both?
- Do players propose times, publish availability, or join an already scheduled session? How are confirmations, cancellations and reminders handled?
- What player counts, time zones, regions, and game/server requirements matter? Who hosts the actual game session?
- Who runs game servers first: players, the author on AWS, or both?
- What platforms should the first client support, and how will the handheld make HTTPS requests?

## Status

Rough design only. No service code, accounts, infrastructure, remote repository, or deployment has been created.

## License

[MIT](LICENSE)
