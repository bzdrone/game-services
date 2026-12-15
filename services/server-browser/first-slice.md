# First slice: Server browser

Lets game servers register themselves with their local IPv4 address and lets signed-in players search for servers they can actually reach, handling both WAN servers and LAN-only servers behind home NAT.

Status: built locally and unit/handler tests pass; not deployed. See [Deployment](../../docs/DEPLOYMENT.md#server-browser-slice-proposed).

## Decisions

- **Auto-detected LAN vs WAN.** A game server determines its own outbound local IPv4 address (for example, via a connectionless UDP dial toward the API host) and sends `address` and `port` without needing to know whether it sits behind NAT. The service compares `address` against the HTTP request's source IP:
  - A public IPv4 matching `source_ip` registers directly as `wan`.
  - An RFC 1918 private IPv4 (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`) registers as a NAT server (`lan`), initially visible only to clients sharing `source_ip`.
  - Any other address (spoofed public IP, loopback, link-local, multicast, or IPv6) is refused.
- **Explicit WAN port forwarding for NAT servers.** A NAT server starts LAN-only so it never advertises an unreachable port. The owning identity can expose it to WAN clients with `PUT /v1/servers/{id}/wan-port` (and close it again with `DELETE /v1/servers/{id}/wan-port`), or pass an optional `wan_port` on `POST /v1/servers` for permanently forwarded hosts. Subsequent heartbeats without `wan_port` preserve the configured WAN port.
- **Implicit reachability and NAT loopback avoidance.** `GET /v1/servers` takes no `reach` filter; it returns only servers the requester can join. Same-network clients (`client_ip == server_public_ip`) receive the server's `lan_address` and internal `port` (`reach: "lan"`), avoiding router NAT loopback issues even when the server also has a forwarded WAN port. External clients see `public_ip` and `wan_port` (`reach: "wan"`).
- **Dynamic `service` names.** Any valid `service` identifier (3–48 characters of `[a-z0-9._-]`, starting and ending with `[a-z0-9]`, no `..`) is accepted without a backend release.
- **Broad self-reported regions.** Servers may optionally tag one of 9 coarse region codes (`na-west`, `na-east`, `sa`, `eu`, `me`, `af`, `as-east`, `as-south`, `oc`), or omit `region` when unspecified.
- **Leases and limits.** Listings expire 90 seconds after their last registration (servers heartbeat every ~30 seconds) and are cleaned up lazily by DynamoDB TTL. Each identity may hold up to 4 active servers.

## API

Five routes behind the JWT authorizer. Unknown JSON fields and unknown query parameters are refused.

| Route | Auth | Purpose |
|---|---|---|
| `POST /v1/servers` | access token | Register or heartbeat a server. Returns `server_id`, `reach` (`lan`, `wan`, or `lan+wan`), addresses/ports, `expires_at`, and `refresh_after`. `200` |
| `GET /v1/servers` | access token | Search reachable servers for `service` (required), with optional `region`, `has_space`, and `q` (case-insensitive name substring). `200` |
| `DELETE /v1/servers/{id}` | access token | Unregister a server owned by the caller. `204` |
| `PUT /v1/servers/{id}/wan-port` | access token | Set the forwarded WAN port on a NAT server owned by the caller. `200` |
| `DELETE /v1/servers/{id}/wan-port` | access token | Clear the forwarded WAN port on a NAT server, returning it to LAN-only. `200` |

### Registration example

```json
POST /v1/servers
{
  "service": "townsweep.1",
  "address": "192.168.1.10",
  "port": 6869,
  "display_name": "Alice's Room",
  "players": 1,
  "max_players": 4,
  "region": "na-west"
}
→ 200 {
  "server_id": "s_...",
  "service": "townsweep.1",
  "reach": "lan",
  "lan_address": "192.168.1.10",
  "port": 6869,
  "expires_at": "2026-12-15T17:01:30Z",
  "refresh_after": 30
}
```

### Search example

```
GET /v1/servers?service=townsweep.1&region=na-west&has_space=true&q=alice
→ 200 {
  "service": "townsweep.1",
  "servers": [
    {
      "server_id": "s_...",
      "display_name": "Alice's Room",
      "address": "192.168.1.10",
      "port": 6869,
      "reach": "lan",
      "players": 1,
      "max_players": 4,
      "region": "na-west"
    }
  ]
}
```

Results are ordered with same-LAN servers first, then by `players` descending, `registered_at` ascending, and `server_id` ascending, capped at 100 entries (scanning up to 500 items from the service partition).

### Errors

Besides the authorizer's `401` and `503 servers_unavailable` when `SERVERS_TABLE_NAME` is unset:

| Status | Code | When |
|---|---|---|
| `413` | `body_too_large` | Body over 4 KB, refused before parsing |
| `400` | `invalid_json` | Not JSON, unknown field, or missing required field |
| `400` | `invalid_service` | Service name breaks the naming rules |
| `400` | `invalid_address` | Address is not a private IPv4 or matching public IPv4 |
| `400` | `ipv4_required` | Client connected over a non-IPv4 address |
| `400` | `invalid_port` | Port outside 1–65535, or `wan_port` differs from `port` on a direct WAN server |
| `400` | `invalid_display_name` | Over 48 chars, leading/trailing space, or non-printable ASCII |
| `400` | `invalid_players` | Negative, over 10000, or `players > max_players` when `max_players > 0` |
| `400` | `invalid_region` | Region is not one of the 9 defined codes |
| `400` | `invalid_server_id` | Malformed server ID |
| `400` | `invalid_query` | Missing `service`, unknown/duplicate query parameter, invalid `has_space`, or `q` over 48 chars |
| `400` | `not_nat_server` | WAN port management called on a direct WAN server |
| `403` | `not_owner` | Caller does not own the server |
| `404` | `player_not_found` | Caller was deleted after the access token was issued |
| `404` | `server_not_found` | No active server has that ID |
| `409` | `server_in_use` | Another identity holds an active lease on the same endpoint |
| `409` | `server_limit` | Caller already has 4 active servers |

## Data

A dedicated on-demand DynamoDB table (`pk` string, `sk` string) with TTL enabled on the numeric `ttl` attribute:

| Item | `pk` | `sk` | Purpose |
|---|---|---|---|
| Listing | `SERVICE#<service>` | `EP#<public_ip>#<lan_address>#<port>` | Authoritative listing, deduplicated per endpoint |
| ID lookup | `SERVER#<server_id>` | `META` | Resolves `{id}` for `PUT`/`DELETE` routes |
| Player membership | `PLAYER#<owner_id>` | `SERVER#<server_id>` | Enforces the 4-server limit and supports `DELETE /v1/me` cleanup |

Searches and reads always check `expires_at > now` rather than relying on DynamoDB TTL deletion timing. `DeleteServer` deletes the listing conditionally on `server_id = :id` so cleaning up an expired reference never removes a newer server that took over the endpoint.

## Flood resistance

In order of cost, requests pass:
1. API Gateway's JWT authorizer and per-route throttling;
2. the 4 KB size limit, strict JSON/query parsing, address classification, and input validation with zero database work;
3. bounded reads (`MaxSearchScan = 500`, `MaxServersPerPlayer = 4`) and conditional writes.

## Code layout

```
internal/servers/   validation, IP classification, leases, search, unit tests
internal/store/     Servers storage interface, DynamoServers, MemoryServers
internal/httpapi/   5 server browser routes; DELETE /v1/me cleans up player servers
internal/app/       wires optional Servers service
cmd/api/            reads optional SERVERS_TABLE_NAME
cmd/local/          wires MemoryServers for local testing
cmd/gsclient/       adds server-register, servers, server-wan-port, server-wan-clear, server-delete
```

## Testing

- **Unit tests (`internal/servers`):** input validation, IP classification, direct WAN vs NAT registration, dual machines on one LAN/port, heartbeats preserving `wan_port`, `SetWANPort`/`ClearWANPort`, ownership, lease expiry and takeover, per-player limit, search filters, LAN-first sorting, 100-result cap, `RemovePlayer`, and concurrent registration.
- **Handler tests (`internal/httpapi`):** `503 servers_unavailable` when unconfigured, direct WAN and NAT/loopback flows with simulated `RemoteAddr`, search filters, `DELETE /v1/me` cleanup, and zero-storage-call checks on bad requests.
- **End to end (local):** `gsclient` flow against `cmd/local`.

## Done when

1. Unit and handler tests pass, and `gsclient` completes register → search → wan-port → wan-clear → delete against the local server. *(Met locally.)*
2. Project Hosting has reviewed and applied the [deployment contract](../../docs/DEPLOYMENT.md#server-browser-slice-proposed) additions. *(Pending.)*
3. End-to-end flow passes against the development deployment. *(Pending.)*
