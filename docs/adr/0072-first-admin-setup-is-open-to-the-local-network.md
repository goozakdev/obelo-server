# First-Admin setup is open to the local network; the claim token covers everywhere else

Supersedes [ADR-0013](./0013-first-admin-claim-token-bootstrap.md).

`POST /api/v1/setup` no longer needs the claim token when the request comes from the local network. From anywhere else it still does. The token is still generated and logged at startup while zero Users exist, and a correct token works from any origin. Setup still closes permanently once the first Admin exists.

A request is **local** when its resolved client address (the per-request origin from `internal/api/forwarded.go`, which honors `OBELO_TRUSTED_PROXIES`) is loopback, private (RFC 1918, `fc00::/7`), link-local unicast, or tailnet CGNAT (`100.64.0.0/10`) — **and** the request carried no `X-Forwarded-For`, `Forwarded` or `X-Real-IP` header that went unresolved. A reverse proxy not listed in `OBELO_TRUSTED_PROXIES` therefore never makes its clients look local: behind Caddy every request arrives from 127.0.0.1, and the forwarding header it adds is exactly what disqualifies it.

`OBELO_SETUP_REQUIRE_CLAIM=true` forces the token for every origin. The handshake carries `setupClaimRequired` (computed per request, always false once setup is closed) so the web app can hide the token field.

## Why
The log-borne token made first run a scavenger hunt for the common case, an operator on the same LAN as the box, while protecting nothing there: anyone on that network can already reach the host. The hijack ADR-0013 feared is an internet-exposed fresh server, and exposed requests are not local, so they keep the token.

## Considered and rejected
- **Fully open setup** — the first-hit hijack ADR-0013 rejected, unchanged.
- **Open for a time window after boot** — a race the attacker only has to win once, and it punishes the operator who starts the server and comes back later.
- **Env-var admin credentials** — rejected in ADR-0013 for the same reasons.

## Known limit
Anything that rewrites client addresses to a private one makes every client local: rootless podman or Docker Desktop port forwarding, a NAT that masquerades inbound traffic, a proxy that sets no forwarding header. A fresh server exposed through such a path is open to first-hit hijack. Set `OBELO_SETUP_REQUIRE_CLAIM=true` there.
