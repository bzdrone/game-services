# Game Services working notes

Read README.md for scope and current status. This project is separate from Pocket Lab and Project Hosting.

## Public and private

This repository aims for public release, although that is not yet decided. Private working notes and sensitive material live in `local/`, a separate private repository inside this one's git-ignored `local/` folder. If `local/` exists, read `local/AGENTS.md` and follow it.

- Write public files so they could be published: no personal details, private paths, account details, budget figures, or private notes about other projects.
- Never copy private content from `local/` into public files without approval and the required publication review.
- The ignore rule is a backup, not the boundary. Never force-add files under `local/`.

## Working rules

- Discuss API and integration changes across project boundaries; do not modify those projects or deploy infrastructure without an explicit request.
- Treat identity, player information, server listings, score integrity, and opt-in scheduling as security and privacy concerns. Do not store secrets or real player data in either repository.
- Do not publish or push without explicit approval and the required publication review. Do not commit without explicit approval.
- Keep proposed features and unresolved design questions distinct from implemented behavior.
- Review designs against [docs/DESIGN-PRINCIPLES.md](docs/DESIGN-PRINCIPLES.md).
- Each project's own instructions apply when working in that project. Do not transfer local-only lab material into a public or potentially public project without the required approval and review.
