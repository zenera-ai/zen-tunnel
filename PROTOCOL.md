# zen-tunnel protocol, version 1

zen-tunnel connects to a Zenera tunnel server (`https://tunnel.<domain>`) over HTTPS. Every
connection is an HTTP/1.1 request with an Upgrade; after `101 Switching Protocols` the
connection carries the protocol below. The connector only connects out.

## Common request headers

| Header                | Value                                                        |
| --------------------- | ------------------------------------------------------------ |
| `Connection`          | `Upgrade`                                                    |
| `Upgrade`             | `zen-tunnel`                                                 |
| `Zen-Tunnel-Protocol` | `1`                                                          |
| `Authorization`       | `Bearer <connector token>` (`zct_…`, one service per token)   |
| `User-Agent`          | `zen-tunnel/<version> (<os>/<arch>)`                          |
| `Zen-Tunnel-Hostname` | The connector machine's host name (shown on the Network page) |

Refusals before the upgrade are JSON `{"error": "<text for the user>"}`:

| Status | Meaning                                                                 | Connector        |
| ------ | ----------------------------------------------------------------------- | ---------------- |
| 401    | Token missing, replaced, or its service removed                          | Stops            |
| 426    | Protocol version not supported: update zen-tunnel                       | Stops            |
| 404    | Unknown or expired stream                                               | Drops the stream |
| 503    | Server not ready or busy                                                | Retries          |

## Control line: `GET /v1/connect`

After 101, newline-delimited JSON objects (at most 8 KiB per line) in both directions.
Unknown message types and fields are ignored, so either side can add some.

Server to connector:

| Message                                                     | Meaning                                                                                |
| ----------------------------------------------------------- | -------------------------------------------------------------------------------------- |
| `{"type":"hello","service":"Sales DB","target":{"host":"localhost","port":5432},"pingMs":20000}` | Logged in. The target is where streams go; sent again when it changes |
| `{"type":"open","stream":"<32 hex>"}`                       | An agent connected: dial the target, then open the stream                              |
| `{"type":"ping"}`                                           | Answer with pong                                                                       |
| `{"type":"bye","reason":"revoked\|replaced\|shutdown\|timeout\|unavailable\|protocol-error"}` | The server closes the line. `revoked` and `replaced` stop the connector |

Connector to server:

| Message                                                                  | Meaning                                         |
| ------------------------------------------------------------------------ | ----------------------------------------------- |
| `{"type":"pong"}`                                                        | Answer to ping                                  |
| `{"type":"failed","stream":"<id>","reason":"refused\|dns\|timeout\|unreachable\|reset\|blocked\|error"}` | Dialing the target for that stream failed |

The server drops a connector silent for three ping intervals; the connector reconnects (with
backoff from 1 s to 1 min and jitter) when the server is silent for three intervals. One
connector per service is online: a new login replaces the old one (`bye replaced`).

## Stream: `GET /v1/stream/<id>`

Sent after dialing the target for an `open`, with the same token. After 101 the connection
carries the service's bytes in both directions, unchanged. A stream id is random, used once,
belongs to the token's service and expires after a few seconds. When either side closes, both
are closed.

## Safety on the connector

The connector never dials cloud metadata or link-local addresses (`169.254.0.0/16`, `fe80::/10`,
`metadata.google.internal`, ...), whatever the server says, and answers `failed blocked`.
`zen-tunnel login --only host:port` pins the one address it may dial.
