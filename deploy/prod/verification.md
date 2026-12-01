# First production rollout verification

- First confirmed rollout to `anchor`: [deploy-prod run 46299149339, attempt 4](https://github.com/r59q/forge-tools/actions/runs/46299149339/attempts/4)
- Rollout completed: 2026-11-29 at 19:31 UTC
- Verification record dated: 2026-12-01 UTC

GitHub Actions reports that the `deploy` job and `Deploy to anchor` step
succeeded. Public verification is pending.

| Check | Result | Blocker |
| --- | --- | --- |
| Both public hostnames resolve outside WireGuard and present trusted TLS certificates for their names | Blocked | Awaiting confirmation of public DNS and nginx readiness for both configured hostnames. |
| Primary `GET /` serves the `SinterGuild` page title | Blocked | Awaiting the primary public endpoint. |
| Management bearer on primary `GET /api/management/v1/repositories` returns `200` and valid JSON | Blocked | Awaiting public ingress and an authorized operator with secure access to the management bearer. |
| Chat bearer on primary `GET /api/chat/v1/chat-metadata` returns `200` and valid JSON | Blocked | Awaiting public ingress and an authorized operator with secure access to the chat bearer. |
| Management bearer on primary `GET /api/chat/v1/chat-metadata` returns `401` | Blocked | Awaiting public ingress and an authorized operator with secure access to the management bearer. |
| Unauthenticated Reactor `GET /v1/subscriptions` returns `401` | Blocked | Awaiting the Reactor public endpoint. |
| A signed push to an existing branch reaches Reactor at `/webhooks/<source-id>` and the forge records `202` with an event ID | Blocked | Awaiting public ingress, an authorized operator with secure access to the Reactor bearer, and a disposable GitHub or Forgejo repository with permission to manage its hook. |
| Authenticated Reactor `GET /v1/events/<event-id>` returns `200` and the matching stored event | Blocked | Awaiting a delivery event ID and an authorized operator with secure access to the Reactor bearer. |
| Test hook and Reactor source are removed after the attempt | Blocked | Awaiting the webhook attempt. |
