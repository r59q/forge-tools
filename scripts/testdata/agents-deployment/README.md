# Agents deployment check

Run from the repository root on Linux with Docker Engine, Compose v2, Node.js
24, Bash, util-linux `script`, curl, jq and OpenSSL. Build the images locally
and cache the nginx image before running the check.

```sh
docker build -f forge-agents/service/Dockerfile -t forge-agents-volume-test .
docker build -f forge-chat/service/Dockerfile -t forge-chat-volume-test .
docker build -f sinterguild/app/Dockerfile -t sinterguild-volume-test .
docker build -f forge-checkouts/service/Dockerfile -t forge-checkouts-volume-test .
docker build -f forge-connector/broker/Dockerfile -t forge-broker-volume-test .
docker build -f forge-connector/proxy/Dockerfile -t forge-proxy-volume-test .
docker build -f forge-tools-management/service/Dockerfile -t forge-management-volume-test .
docker pull nginx:1.28-alpine
bash scripts/agents-volume-test.sh \
  forge-agents-volume-test forge-chat-volume-test sinterguild-volume-test \
  forge-checkouts-volume-test forge-broker-volume-test forge-proxy-volume-test forge-management-volume-test
```

The check uses disposable Compose projects, a loopback TLS listener, a local
Git origin and synthetic Codex and subscriber credentials. It runs the
Compose file and Bash commands returned by SinterGuild, with local images,
fixture trust and isolated Docker networks supplied by a test override. The
test answers the hidden enrollment prompt on a pseudo-terminal. The central
deployment starts with two private worker networks attached to nginx.
Pairing leaves the central stack untouched, and no worker publishes a port.

The check covers configured-upstream persistence, scoped checkouts, per-worker
approval, live transcript and input, and reopening a chat after recreating
its worker project with its volumes. To exercise expiry promptly, the test
backdates a pending enrollment in the disposable Chat database. It also checks
replay, revocation and credential redaction in public responses and logs.
