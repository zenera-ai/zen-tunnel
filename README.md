# zen-tunnel

Connect a database or any TCP service in your own network (a laptop, an office server, a
private VPC) to [Zenera](https://zenera.ai) agents. zen-tunnel only connects **out** over HTTPS
(port 443): no inbound port, no VPN, no public address for your database.

Agents never see your address or this token: they connect to a local port in their sandbox and
Zenera passes the connection to zen-tunnel, which connects to your service.

## Install

```sh
brew install zenera-ai/tap/zen-tunnel          # macOS, Linux
scoop bucket add zenera https://github.com/zenera-ai/scoop-bucket && scoop install zen-tunnel   # Windows
go install github.com/zenera-ai/zen-tunnel@latest                  # from source (Go 1.24+)
```

Or download a binary from [Releases](https://github.com/zenera-ai/zen-tunnel/releases) (`.deb`
and `.rpm` too), or run the Docker image `ghcr.io/zenera-ai/zen-tunnel`.

## Use

1. In Zenera: your project → **Network → Private services → Connect a service → In my network
   (zen-tunnel)**, with the address as this machine sees it (e.g. `localhost:5432`). Save, then
   **Set up connector**: you get a token (shown once) and the server URL.
2. On a machine that can reach the service:

   ```sh
   zen-tunnel login --server https://tunnel.<your Zenera domain> zct_...
   brew services start zen-tunnel        # or: zen-tunnel run
   ```

3. The Network page shows **Connector online**; **Test** checks the whole path.

`zen-tunnel list` shows saved services, `zen-tunnel logout <name>` forgets one. One zen-tunnel can
serve several services (one `login` each). A new token in Zenera disconnects the old one.

| Setting               | How                                                             |
| --------------------- | --------------------------------------------------------------- |
| Outbound proxy        | `HTTPS_PROXY`, `NO_PROXY`                                       |
| Pin the address       | `zen-tunnel login --only localhost:5432 ...`                    |
| Config file           | `ZEN_TUNNEL_CONFIG`, default under the user's config directory |
| Docker                | `docker run -v $PWD:/config ghcr.io/zenera-ai/zen-tunnel` (after `login` with the same `ZEN_TUNNEL_CONFIG`) |

## Security

- The token lets its holder act as the connector of **one** service. Keep it secret; create a new
  one in Zenera if it leaks (the old one stops at once).
- The machine running zen-tunnel decides what it can reach. zen-tunnel dials only the address
  Zenera sends for that service, and never cloud metadata or link-local addresses.
- Use your database's own TLS and a read-only user for agents where you can.

See [PROTOCOL.md](PROTOCOL.md) and [SECURITY.md](SECURITY.md).

## Development

```sh
go test -race ./...
go build -o zen-tunnel .
```

Releases: push a `v*` tag; GoReleaser builds binaries, packages, the Docker image, the Homebrew
formula (`zenera-ai/homebrew-tap`) and the Scoop manifest (`zenera-ai/scoop-bucket`).

License: Apache-2.0.
