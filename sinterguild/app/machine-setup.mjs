import { readFile } from "node:fs/promises";
import { isIP } from "node:net";

const template = await readFile(new URL("./machine-compose.yaml", import.meta.url), "utf8");
const prerequisites = [
  "Docker Engine with the Docker Compose v2 plugin, permission to run Docker, and Bash installed.",
  "Outbound HTTPS to GHCR, SinterGuild (including WebSocket upgrades), the deployment’s Connector proxy, and the providers you use.",
  "The SinterGuild administrator must complete the one-time worker and Connector ingress setup in deploy/prod/README.md.",
];

/** Validate a public origin before embedding it in Compose. */
export function publicOrigin(raw) {
  const url = URL.parse(raw);
  if (!url || !/^https?:\/\/[^/?#@]+\/?$/.test(raw)) throw new Error("Invalid SinterGuild origin");
  const hostname = url.hostname.replace(/^\[|\]$/g, "");
  const ip = isIP(hostname);
  const loopback = hostname === "localhost" || hostname.startsWith("127.") && ip === 4 || hostname === "::1";
  if ((!ip && !/^[a-z0-9.-]+$/.test(hostname)) || url.username || url.password || (url.protocol !== "https:" && !loopback)) {
    throw new Error("Invalid SinterGuild origin");
  }
  return url.origin;
}

/** Resolve the public authority preserved by ingress when an explicit URL is absent. */
export function pairingOrigin(host, configured) {
  if (configured) return configured;
  if (!host) throw new Error("Missing SinterGuild authority");
  const origin = publicOrigin(`https://${host}/`);
  const hostname = new URL(origin).hostname;
  if (hostname === "localhost" || /^127\.(?:\d+\.){2}\d+$/.test(hostname) || hostname === "[::1]") {
    return publicOrigin(`http://${host}/`);
  }
  return origin;
}

/** Add copyable, credential-free instructions to an operator enrollment response. */
export function machineSetup({ machineId, enrollmentCode, expiresAt }, origin, expected) {
  if (typeof machineId !== "string" || !/^[0-9a-f]{32}$/.test(machineId) || expected && machineId !== expected ||
    typeof enrollmentCode !== "string" || !enrollmentCode.trim() || typeof expiresAt !== "string" || !Number.isFinite(Date.parse(expiresAt))) {
    throw new Error("Invalid machine enrollment");
  }
  const sinterGuildUrl = publicOrigin(origin);
  const compose = template.replaceAll("__MACHINE_ID__", machineId).replaceAll("__SINTERGUILD_URL__", sinterGuildUrl);
  const commands = pairCommands(machineId);
  return { machineId, enrollmentCode, expiresAt, instructions: { compose, commands, prerequisites, sinterGuildUrl } };
}

function pairCommands(machineId) {
  const project = `sinterguild-${machineId}`;
  return `bash <<'SINTERGUILD_ENROLL'
set +a +x
set -e
set -o pipefail
compose() { docker compose -p ${project} -f compose.yaml "$@"; }
compose pull worker
unset code
read -rsp 'Paste the enrollment code and press Enter: ' code </dev/tty
printf '\\n' >&2
printf '%s\\n' "$code" | compose run --rm --no-deps -T --name ${project}-enroll worker -enroll -replace
unset code
compose pull agents checkouts
compose up -d --force-recreate
SINTERGUILD_ENROLL`;
}
