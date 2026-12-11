# Game Services

A private project for online services used by games. Pocket Lab is a potential first client, but Game Services is a separate project intended to be usable by other games too.

This is an initial scope, not an implementation. No technology, hosting provider, API contract, or delivery order has been chosen.

## Service ideas

- **Identity and login:** give players identities and a way to sign in. Guest access and account linking are possibilities to evaluate.
- **Server browser:** let players discover available game servers and obtain the information needed to join them.
- **Leaderboards:** record and display scores or rankings, with rules appropriate to each game.
- **Scheduled matchmaking:** help players opt in to playing at an agreed future time, like scheduling a meeting. This is distinct from immediate matchmaking or asynchronous turn-based gameplay. Players could express interest or availability, receive a proposed session, and choose whether to join; the precise flow remains to be designed.
- **Later possibilities:** immediate matchmaking, lobbies, player profiles and statistics.

These are candidate capabilities, not a promise to build them all in the first release. Placeholder notes live in:

- [Identity and login](services/login/README.md)
- [Server browser](services/server-browser/README.md)
- [Leaderboards](services/leaderboards/README.md)
- [Scheduled matchmaking](services/scheduled-matchmaking/README.md)

## Boundaries

- Game Services owns its service behavior, API and data design.
- Pocket Lab remains a separate game and potential client; integration requires an agreed interface.
- Project Hosting owns its deployment targets and infrastructure. Coordinate deployment separately; no deployment is configured here.
- This project starts private. Do not publish, deploy, or push it without explicit approval and the required review. Do not put credentials, personal player data, or production configuration in the repository.

## Initial design questions

- Who can create a scheduled session: a player, a game, or the service? Is it public, invite-only, or both?
- Do players propose times, publish availability, or join an already scheduled session? How are confirmations, cancellations and reminders handled?
- What player counts, time zones, regions, and game/server requirements matter? Who hosts the actual game session?
- Which identity and trust model is appropriate for server listings and score submissions?
- Which capability should be the first end-to-end slice, and what platforms should its first client support?

## Status

Scoping only. No service code, accounts, infrastructure, remote repository, or deployment has been created.
