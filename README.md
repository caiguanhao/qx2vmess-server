# qx2vmess-server

A small standalone HTTP server that fetches a **Quantumult X** subscription and serves it in the standard **V2RayN / V2Ray** subscription format (base64-encoded list of `vmess://` URIs).

It is meant to sit behind an unmodified Caddy using `reverse_proxy`, so you do not need to build a custom Caddy binary with a plugin.

## Build

Requires Go 1.25+.

```bash
go build -trimpath -ldflags "-s -w" -o qx2vmess-server .
```

## Usage

```bash
./qx2vmess-server \
  -listen 127.0.0.1:18081 \
  -upstream https://upstream.example.com/subscribe
```

### Flags

| Flag | Default | Description |
| --- | --- | --- |
| `-listen` | `127.0.0.1:18081` | Address to listen on |
| `-upstream` | (required) | Quantumult X subscription URL to fetch |
| `-user-agent` | `Quantumult%20X/1.0` | `User-Agent` sent upstream |
| `-cache-ttl` | `10m` | In-memory cache duration. `0` disables caching |
| `-timeout` | `15s` | HTTP timeout for fetching upstream |

Endpoints:

- `GET /healthz` -> `ok`
- Any other `GET`/`HEAD` path -> converted subscription (`text/plain; charset=utf-8`)

The upstream response may be base64-encoded or plain text. `vmess=...` (Quantumult X) lines are converted to `vmess://base64(JSON)`; existing `vmess://...` lines are passed through unchanged; other protocols are ignored.

If the cache expired and the upstream fetch fails, the last cached result is served with `X-QX2VMess-Stale: true`. If there is no cache, the server returns `502 Bad Gateway`.

## Caddy

Keep using the stock Caddy binary and reverse proxy to this server:

```caddy
example.com {
    handle /passwall-sub {
        reverse_proxy 127.0.0.1:18081
    }
}
```

Then point your client's subscription URL to `https://example.com/passwall-sub`.

## systemd

On a Linux machine with systemd, install the service as root:

```bash
sudo ./qx2vmess-server -install-service \
  -upstream https://upstream.example.com/subscribe \
  -listen 127.0.0.1:18081
```

This copies the binary to `/usr/local/bin/qx2vmess-server`, writes `/etc/systemd/system/qx2vmess-server.service` (mode 0600, since it contains your upstream URL), then runs `systemctl daemon-reload`, `systemctl enable`, and `systemctl restart`.

Service options:

| Flag | Default | Description |
| --- | --- | --- |
| `-install-service` | `false` | Install/update the binary and unit file, enable and restart the service |
| `-uninstall-service` | `false` | Stop and disable the service, remove the unit file and installed binary |
| `-service-name` | `qx2vmess-server` | systemd service name |
| `-service-binary` | `/usr/local/bin/<service-name>` | Absolute path where the service binary is installed |

To update the service after changing flags or upgrading the binary, run `-install-service` again with the same options. To uninstall:

```bash
sudo qx2vmess-server -uninstall-service
```

If you used a custom `-service-name` or `-service-binary`, pass the same values to `-uninstall-service`.

## Security

The converted response contains your proxy credentials (UUID). Bind the server to `127.0.0.1` and protect the public Caddy route with an unguessable path or authentication.

## Development

```bash
go test ./...
```
