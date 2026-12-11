# Design principles

Use these principles to review system designs, including service APIs, data, infrastructure, tools, and client integrations. They apply to both the people building and maintaining a system and the people using it: players, game developers calling the API, and operators. Concrete architecture, conventions, and implementation plans belong in the service notes.

## Orthogonality

Keep choices independent when they change for different reasons. A new way to sign in should not require rewriting how access tokens are issued. A change to how a leaderboard is displayed should not change how scores are stored. Use a boundary where it makes either side easier to change or test on its own, not just to add another layer.

**Review:** If one requirement changes, what else must change, and why?

## Elegance

Use the smallest mechanism that covers the real cases. A common case should not have to configure concepts it does not use. Before adding a flag, a framework, a new AWS service, or a new abstraction, try the straightforward design and check it against another concrete use. Elegance is clarity of the whole design, not cleverness or the fewest lines of code.

**Review:** What is the simpler alternative, and what real case rules it out?

## DRY (Don't Repeat Yourself)

Give each shared rule or fact one authoritative home. Other systems can read it, derive views from it, or keep a cache without becoming another authority. Reuse behaviour that must change together; don't merge things that only happen to look alike today. For example, a published top-10 JSON file is a view derived from the stored scores, not a second record of them.

**Review:** If this rule changes, how many places must be updated correctly?

## Efficiency

Spend runtime resources, money, and development effort where they improve the result. Avoid needless work, but don't trade a clear design for an unmeasured saving. Identify the relevant budget (monthly cost, idle cost, request latency, cold-start time, database reads and writes, or another cost) and measure in a representative workload before making a costly optimization.

**Review:** What cost matters here, and what evidence says the design meets it?

## Minimum cognitive load

- **For developers:** use consistent terms, visible ownership, and one clear way to do common things. A maintainer should be able to trace a request from the API route to its stored result without holding unrelated machinery in mind.
- **For players and other users:** keep behaviour predictable, make the current state and the result of an action visible when they matter, and remove unnecessary steps or things to remember. A player should not have to type, choose, or remember anything the service can handle for them. For API users, keep routes, errors, and status codes consistent across services.

**Review:** Can a new maintainer explain how it works, and can a new user work out what they can do and what just happened?

### Function-name grammar

A caller should be able to tell what a function does from the grammar of its name:

| Role | Grammar | Example |
|---|---|---|
| Command | Verb, then object, then an optional qualifier | `CreatePlayer` |
| Value query | Say what value is read | `DisplayName` |
| Yes/no query | Ask a question with *is*, *has*, or *can* | `IsBanned` |
| Notification | Name what already happened, not what should happen | `OnPlayerDeleted` |

For commands, use **subject → verb → object**, followed by any qualifier. In a method call the receiver is the subject: `store.DeletePlayer(id)` reads as "store deletes player." Don't repeat the receiver in the method name. Keep this order consistent across commands.

Use the same verb for the same operation. Don't give a call that changes state a query name.

Go convention: a simple accessor is named for its value, without `Get` (`DisplayName`, not `GetDisplayName`). A query that does real work, such as reading from the database, uses a verb that says so (`LoadPlayer`). These examples show grammar; follow Go's naming conventions and keep names required by an API.

The same grammar applies to HTTP routes: `GET` only reads and never changes state; `POST`, `PUT`, and `DELETE` act on the resource named by the path.

**Review:** Can a caller tell whether the function acts, answers, or reports an event without reading its body?

## Applying the principles

For a design review, name the behaviour and its users, compare the simplest viable alternatives, and use the questions above to explain the choice. Scale the evidence to the decision: a code path or focused test for a small change, a cost estimate or measured bill for a spending trade-off, or a load test for a performance claim. Distinguish what was observed from what is still expected. If principles pull in different directions, state the trade-off and what would make us revisit it. A short explanation is better than a checklist that nobody uses.

## Comparing project copies

Each project keeps its own `docs/DESIGN-PRINCIPLES.md` so the guidance is available without another checkout. This copy was adapted from Pocket Lab's. Keep the headings of shared principles aligned so changes are easy to compare:

```sh
git diff --no-index -- path/to/first/docs/DESIGN-PRINCIPLES.md path/to/second/docs/DESIGN-PRINCIPLES.md
```

Borrow useful changes in either direction after review; neither copy is upstream. Keep project-specific examples and decisions in the relevant project docs. If the principles themselves differ deliberately, say why rather than forcing the copies back into sync.

Deliberate differences in this copy:

- Examples are about services, data, and cost rather than gameplay and engine code.
- Efficiency names money and idle cost as budgets, because the services must cost nothing while unused.
- The Pocket Lab-specific terminology guidance (engine, kit and game) is left out.
- Function-name examples follow Go conventions, and the grammar is extended to HTTP routes.
