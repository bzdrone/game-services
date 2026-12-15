# Server browser

Lets game servers register themselves and lets players find servers to join.

Status: the [first slice](first-slice.md) is built locally and its tests pass; not yet deployed. The notes below capture the initial design and remaining future ideas.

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
POST   /v1/servers            {"service": "townsweep.1", "address": "192.168.1.10", "port": 6869, ...}
PUT    /v1/servers/{id}/wan-port  {"port": 7000}
DELETE /v1/servers/{id}/wan-port
DELETE /v1/servers/{id}
```

- **Address and automatic LAN/WAN detection:** the game server determines its local outbound IPv4 address (for example, via a connectionless UDP dial) and sends `address` + `port`. The service reads the public IP from the request's source IP. A public `address` matching the source IP registers directly as `wan`; an RFC 1918 private `address` registers as a NAT server (`lan`), initially visible only on the same network until an admin/owner enables a forwarded WAN port via `PUT /v1/servers/{id}/wan-port` (or optional `wan_port`). See [the first slice](first-slice.md) for full details.
- **Service name:** game plus protocol or ruleset version, such as `townsweep.1`.
- **No duplicates:** the same (service, public IP, LAN address, port) refreshes the existing entry and returns the same server ID. The LAN address is part of the key so two machines on one network can each host on the same port.
- **Lease:** an entry expires 90 seconds after its last registration. A running server re-registers about every 30 seconds and calls `DELETE` on a clean shutdown.
- **Optional details**, sent with each re-registration: display name, current and maximum players, broad region (`na-west`, `na-east`, `sa`, `eu`, `me`, `af`, `as-east`, `as-south`, `oc`).
- **Requires an access token** from the [login service](../login/README.md). A guest token is enough and needs no player input. Tokens allow a per-identity limit (4 active servers each) and bans.

## Search

```
GET /v1/servers?service=townsweep.1[&region=na-west&has_space=true&q=alice]
```

- Returns address, port, reach (`lan` or `wan`), display name, region, and player counts for unexpired entries the client can reach: every `wan` server, plus `lan` servers on the client's own network (returning the LAN address on the same network to avoid NAT loopback issues).
- Requires an access token, to limit scraping.

## Storage and cleanup

- DynamoDB table keyed by service, holding each entry's expiry time.
- Searches skip expired entries. DynamoDB's automatic expiry deletes them later. That deletion is not immediate, so searches must never rely on it.
- Nothing runs in the background, so an empty server list costs nothing.

## Decided: players host servers first

Players run the first game servers on their own machines. Game servers hosted by the project are a later option, added only once player funding can pay for them (see [Funding](../../README.md#funding-proposed)). Until then no game servers run on AWS, so servers add nothing to hosting costs beyond registration and search requests. A server exists only while its host's machine runs it.

## WAN and LAN-only servers

Registration supports two reachability modes (determined automatically from the server's reported local IP vs its public source IP, plus optional WAN port forwarding on NAT hosts):

| | WAN | LAN-only |
|---|---|---|
| Who can join | Anyone on the internet | Only players on the host's own network (home LAN or Wi-Fi) |
| Address returned | Public address (request source IP) and WAN port (or LAN address for same-network clients) | LAN address supplied by the server, such as `192.168.1.10`, and port |
| Who sees it in search | Every signed-in client | Only clients whose request comes from the same public IP as the server's registration |
| Host's router | Direct public IP, or port forwarded + `wan-port` set | No changes |
| Host's home IP exposed | Yes, to anyone who can search | No; the LAN address is only shown on the same network |

The first servers, starting with the author's, are LAN-only.

How "same network" is decided: a home network usually reaches the internet through one public IPv4 address, so the server and its local players appear to the service from the same address. This is the modern form of `servserv`'s gateway swap. Limits:

- **Shared public addresses.** Some internet providers and mobile networks put many households behind one public address (carrier-grade NAT). Strangers on the same provider could then see a LAN-only listing: its name and private LAN address. They cannot connect to it, because the LAN address is not reachable from outside the network.
- **IPv6.** Devices on one network can have different public IPv6 addresses, which breaks the match. Keep the API IPv4-only at first, or match on the IPv6 network prefix later.
- **Mixed setups.** A server and a player on the same Wi-Fi but behind different routers or a VPN appear as different networks.
- **Wi-Fi that isolates devices,** common on guest networks, can block LAN play even when the listing appears.

Alternative or complement: games can also find LAN servers without the service, by broadcasting on the local network. That works offline, but some Wi-Fi networks block broadcasts. The service-based listing keeps one server list for both kinds. The choice belongs to each game.

## Cost

Re-registering every 30 seconds is about 86,000 requests per month for each running server. With no servers running there are none. The re-registration interval is the main cost lever.

## Network and privacy limits

- **WAN home hosting:** a player hosting a WAN server from home needs a forwarded port (and to set `wan-port`), or other players cannot connect. Relay and NAT traversal are out of scope for now. LAN-only servers and servers with public IPs do not have this problem.
- **Exposed addresses:** a WAN player-hosted server's home IP address is visible to anyone who can list it. This is inherent to direct connection. Requiring a token limits who can list; it does not hide the address.
- **Unverified details:** a server can misstate its name or player count. The address and port are the only details the service can trust, and only the public address is checked.

## Later

- **Join tickets:** before connecting, a client gets a short-lived signed ticket from the service and presents it to the game server, so the server knows who is joining and that they are signed in.
- **Private servers:** unlisted player-hosted WAN servers reachable by a join code, so a host can play with friends over the internet without being listed publicly.
- **Reachability check:** confirm the registered port answers before listing it.
- **Project-hosted servers:** once funded by players, servers started on demand and stopped when idle (Project Hosting's planned game servers) would register here as WAN servers. They are shared and public; the funding pool sets how many can run. The project does not host private servers for individuals.

## Open questions

- Which Pocket Lab game is the first multiplayer client, and what does its service name and version look like?
- Should search work without a token, for a public web page listing servers?
