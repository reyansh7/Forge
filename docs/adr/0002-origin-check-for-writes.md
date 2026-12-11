# ADR 0002: Check the origin of state-changing requests

Status: proposed (not committed). Date: 2026-12-11.

## Context
Deployed apps are untrusted and are served from the dashboard's host on another port or a
`*.localhost` name. Browsers treat these as the same site, so `SameSite=Lax` still attaches the
operator's session cookie to requests an app makes, and `decodeJSON` accepts any content type.

## Decision
Two layers. (1) Caddy removes only the `forge_session` cookie on routes to deployed apps.
(2) The API refuses non-GET/HEAD/OPTIONS requests with 403 unless `Sec-Fetch-Site` is
`same-origin` or `none`, or `Origin` matches `FORGE_PUBLIC_BASE`, or (when the browser sent no
`Sec-Fetch-Site`) `Origin` matches the request host or `X-Forwarded-Host`. Requests with neither
header (curl, CLI, GitHub webhooks) pass.

## Alternatives
- CSRF token: more moving parts in the dashboard, same protection here.
- Require `Content-Type: application/json`: several routes accept empty POSTs (stop, restart).
- Move the cookie to `Path=/forge-api`: does not stop cross-site requests and may break server-side pages.

## Consequences
Verified headers: the Next.js rewrite forwards `Origin` and `Sec-Fetch-Site` and sets
`X-Forwarded-Host`. A non-browser client that sends a foreign `Origin` is refused. A container's
published loopback port bypasses Caddy, so a browser opening it still sends the cookie.
