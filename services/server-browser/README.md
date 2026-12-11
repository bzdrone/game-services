# Server browser

Lets game servers register themselves and lets players find servers to join.

No implementation or API exists yet. Everything below is a proposed rough design, not built behavior.

## Starting point: the Organic Games service server

The author's Organic Games project (2000–2005) had a dead-simple "service server", `servserv`, with two text commands over TCP:

```
C: add MoveServer.1 6869          C: list MoveServer.1
S: done                           S: 192.168.1.10:6869
                                  S: 192.168.1.20:4490
                                  S: done
```

Ideas kept from it:

- **The address comes from the connection, not from the server's message.** A server can only list itself, never someone else's address.
- **The version is part of the service name** (`MoveServer.1`), so clients only find compatible servers.
- **No separate cleanup process.** `servserv` checked listed servers as part of handling requests. Here, leases do that job.

Gaps it had that this design fills: no authentication, duplicate entries when a server registered twice, and an in-memory list lost on restart.

## Registration

```
POST   /v1/servers            {"service": "townsweep.1", "port": 6869, ...}
DELETE /v1/servers/{id}
```

- **Address:** taken from the request's source IP. Only the port is supplied.
- **Service name:** game plus protocol or ruleset version, such as `townsweep.1`.
- **No duplicates:** the same (service, IP, port) refreshes the existing entry and returns the same server ID.
- **Lease:** an entry expires about 90 seconds after its last registration. A running server re-registers about every 30 seconds and calls `DELETE` on a clean shutdown.
- **Optional details**, sent with each re-registration: display name, current and maximum players, region.
- **Requires an access token** from the [login service](../login/README.md). A guest token is enough and needs no player input. Tokens allow a per-identity limit (a few servers each) and bans.

## Search

```
GET /v1/servers?service=townsweep.1
```

- Returns address, port, display name and player counts for unexpired entries.
- Filters such as region and "has space" can come later.
- Requires an access token, to limit scraping.

## Storage and cleanup

- DynamoDB table keyed by service, holding each entry's expiry time.
- Searches skip expired entries. DynamoDB's automatic expiry deletes them later. That deletion is not immediate, so searches must never rely on it.
- Nothing runs in the background, so an empty server list costs nothing.

## Cost

Re-registering every 30 seconds is about 86,000 requests per month for each running server. With no servers running there are none. The re-registration interval is the main cost lever.

## Network and privacy limits

- **Home hosting:** a player hosting from home needs a forwarded port, or other players cannot connect. Relay and NAT traversal are out of scope for now. Servers hosted on AWS do not have this problem. `servserv` worked around the same issue on the author's own LAN by swapping a gateway address for the public one.
- **Exposed addresses:** a player-hosted server's home IP address is visible to anyone who can list it. This is inherent to direct connection. Requiring a token limits who can list; it does not hide the address.
- **Unverified details:** a server can misstate its name or player count. The address and port are the only details the service can trust, and only the address is checked.

## Later

- **Join tickets:** before connecting, a client gets a short-lived signed ticket from the service and presents it to the game server, so the server knows who is joining and that they are signed in.
- **Private servers:** unlisted servers reachable by a join code.
- **Reachability check:** confirm the registered port answers before listing it.
- **On-demand servers:** Project Hosting's planned game servers, started on demand and stopped when idle, would register here like any other server.

## Open questions

- Who will run servers first: players, the author on AWS, or both?
- Which Pocket Lab game is the first multiplayer client, and what does its service name and version look like?
- Should search work without a token, for a public web page listing servers?
