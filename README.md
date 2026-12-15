# Game Services

A project for online services used by games. Pocket Lab is a potential first client, but Game Services is a separate project intended to be usable by other games too.

Early brainstorming chose AWS, scale-to-zero serverless hosting and Go, and sketched login, server registration and search, and leaderboards. Guest login is built and has a development deployment for testing; the rest is rough design. See [Status](#status).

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

Guest login implements the parts it needs, and only its development deployment exists. The rest is proposed.

- **Cost follows use.** Nothing runs while no one is playing: no servers, NAT gateways, load balancers or database instances. The first request after idle wakes the service.
- **One API.** An API Gateway HTTP API in front of one Go Lambda function that handles every route. One shared function means fewer cold starts at low traffic. Routes are versioned (`/v1/...`).
- **Storage:** one DynamoDB on-demand table per service. Published read-only views, such as leaderboard top-N, are JSON files on S3 behind CloudFront.
- **Identity:** the [login service](services/login/README.md) issues guest identities and short-lived access tokens. The other services require those tokens.
- **Flood resistance:** clients do more work than the server. Requests are rejected in order of cost (API Gateway's token check and throttling, then cheap checks in the function, then the database); unauthenticated writes need a proof of work; public reads are static files on CloudFront. Details in the [first slice](services/login/first-slice.md#flood-resistance).
- **Limits:** throttling on the API stage is the main abuse limit. Project Hosting's account-wide budget cutoff would turn the API off too; see [Leaderboards](services/leaderboards/README.md#budget-cutoff-proposed).
- **Hosting:** AWS. Project Hosting owns all the Terraform: a reusable module for a Lambda function behind an HTTP API, and the deployment itself. This repository states what the services need in the [deployment contract](docs/DEPLOYMENT.md), and holds no infrastructure code.

Proposed order:

1. Guest login, designed in detail as the [first slice](services/login/first-slice.md), then the Time to Spare leaderboard once the game's score exists.
2. Server registration and search, when a multiplayer Pocket Lab game needs them.
3. Scheduled matchmaking, building on player identities and the server list.

## Funding (proposed)

Hosting costs money once people use the services. The spending model:

1. **A personal monthly cap.** The author fronts up to a fixed amount each month. When spending passes it, the budget cutoff shuts the services down until the cap is raised or the next month starts.
2. **Revenue raises the cap.** Higher hosting costs are only affordable with income, such as Patreon. The cap is raised deliberately to match income, never automatically.

The cutoff is not a hard limit. Billing data lags by hours, so spending can overshoot before shutdown. A few charges continue while the services are off, such as stored data and DNS. The cap covers the whole AWS account, so these services share it with other hosted projects.

The plan is to ask for support, not to sell access, so that a paused or shut-down service does not break a promise to paying players.

- **First: Patreon.** A Patreon page for supporters. Since August 2025, Patreon takes a 10% platform fee from new creators, plus payment processing (checked December 2026).
- **To investigate: Ko-fi.** One-off tips and memberships; not yet evaluated or planned.
- **Later: itch.io.** "Pay what you want" or donations on a game's itch.io page, once Pocket Lab has something worth downloading.
- **Later: project-hosted game servers.** Players host servers at first. Servers run by the project are added only once player funding, such as Patreon, can pay for them. Funding goes into one pool, and the pool sets how many shared, public servers the project can run. Supporters do not get private servers; anyone who wants a private server hosts their own.
- **Not planned:** taking payments directly, selling server time, or selling through Steam.
- **To discuss:** whether a Patreon payment could start services back up after a budget cutoff, for example through a Patreon webhook. Questions include whether that conflicts with "the cap is raised deliberately, never automatically", how much one payment should buy, and whether payment notifications can be trusted and arrive in time.
- **Possible later:** linking a Patreon membership to a player account for supporter perks. This would be another linked provider in the [login service](services/login/README.md). Only a supporter flag would be stored, never payment details.

Payments stay on the platforms, which handle cards and refunds. Income is still taxable; get tax advice once money comes in.

## Boundaries

- Game Services owns its service behavior, API and data design.
- Pocket Lab remains a separate game and potential client; integration requires an agreed interface.
- Project Hosting owns deployment targets, infrastructure code, Terraform state and applies. Game Services owns the code, the build and the [deployment contract](docs/DEPLOYMENT.md); a release that changes the contract says so, and hosting updates the deployment first. No deployment is configured here.
- This repository aims for public release, though that is not yet decided. Private working notes live in a separate, git-ignored `local/` repository; see [AGENTS.md](AGENTS.md). Do not publish, deploy, or push without explicit approval and the required review. Do not put credentials, personal player data, or production configuration in the repository.

## Initial design questions

- Who can create a scheduled session: a player, a game, or the service? Is it public, invite-only, or both?
- Do players propose times, publish availability, or join an already scheduled session? How are confirmations, cancellations and reminders handled?
- What player counts, time zones, regions, and game/server requirements matter? Who hosts the actual game session?
- What platforms should the first client support, and how will the handheld make HTTPS requests?

## Status

- **Login, guest identity:** the first slice is built and its tests pass. Project Hosting deployed it to a development environment on AWS (2026-12-10), and the command-line client completed the full flow against it. Since 2026-12-11 the deployment has its own budget cutoff and an issuer on the host's own domain. Test players only; real players are a separate decision. See [services/login/first-slice.md](services/login/first-slice.md).
- **Google account linking:** the service side is built and its tests pass (2026-12-12); not deployed. See [services/login/google-linking.md](services/login/google-linking.md).
- **Leaderboards:** the first slice, a public Time to Spare board, is deployed to the development environment (2026-12-11) and passed end to end there. Test players only. See [services/leaderboards/first-slice.md](services/leaderboards/first-slice.md).
- **Server browser:** the first slice is built locally and its tests pass (2026-12-15); not deployed. See [services/server-browser/first-slice.md](services/server-browser/first-slice.md).
- **Everything else:** rough design only.

There is no production deployment and no remote repository.

## AI assistance

AI tools help with this project; see [AI-ASSISTANCE.md](AI-ASSISTANCE.md). The project contains code and documentation only, with no generated media.

## License

[MIT](LICENSE)
