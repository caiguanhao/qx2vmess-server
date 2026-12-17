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

Example `/etc/systemd/system/qx2vmess-server.service`:

```ini
[Unit]
Description=qx2vmess subscription converter
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/qx2vmess-server -listen 127.0.0.1:18081 -upstream https://upstream.example.com/subscribe
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now qx2vmess-server
```

## Security

The converted response contains your proxy credentials (UUID). Bind the server to `127.0.0.1` and protect the public Caddy route with an unguessable path or authentication.

## Development

```bash
go test ./...
```
