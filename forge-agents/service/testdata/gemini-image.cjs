// Run with the service image's default user and --network none.
const assert = require("node:assert/strict");
const { execFile } = require("node:child_process");
const { once } = require("node:events");
const { access, constants, mkdtemp, mkdir, writeFile, rm } = require("node:fs/promises");
const { createServer } = require("node:http");
const { tmpdir } = require("node:os");
const { join } = require("node:path");
const { promisify } = require("node:util");

const exec = promisify(execFile);
const key = "synthetic-gemini-image-key";
const mcpToken = "synthetic-mcp-token";
const settingsPath = "/etc/forge-agents/gemini.json";

function reportFailure(error) {
  const detail = [error.stack, error.stderr, error.stdout].filter(Boolean).join("\n");
  if (process.env.GITHUB_ACTIONS === "true") {
    const annotation = detail.replaceAll("%", "%25").replaceAll("\r", "%0D").replaceAll("\n", "%0A");
    console.error("::error::" + annotation);
    return;
  }
  console.error(detail);
}

async function reply(req, res, seen) {
  const isMCP = req.url === "/mcp";
  if (isMCP && req.method !== "POST") {
    res.writeHead(405, { allow: "POST" }).end();
    return;
  }

  const body = await Array.fromAsync(req);
  if (isMCP) {
    assert.equal(req.headers.authorization, "Bearer " + mcpToken);
    const request = JSON.parse(Buffer.concat(body));
    if (request.method === "initialize") {
      seen.mcp = true;
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ jsonrpc: "2.0", id: request.id, result: {
        protocolVersion: request.params.protocolVersion, capabilities: {}, serverInfo: { name: "fixture", version: "0" },
      } }));
    } else {
      res.writeHead(202).end();
    }
    return;
  }
  assert.match(req.url, /^\/v1beta\/models\/gemini-2\.5-flash:streamGenerateContent\b/);
  assert.equal(req.headers["x-goog-api-key"], key);
  assert.equal(req.headers.authorization, undefined);
  seen.model = true;
  const result = { candidates: [{ content: { role: "model", parts: [{ text: "OK" }] }, finishReason: "STOP" }] };
  res.writeHead(200, { "content-type": "text/event-stream" }).end("data: " + JSON.stringify(result) + "\n\n");
}

async function configure(home) {
  const work = join(home, "work");
  await mkdir(join(work, ".gemini"), { recursive: true, mode: 0o700 });
  await mkdir(join(home, ".gemini"), { mode: 0o700 });
  for (const dir of [home, work]) {
    await writeFile(join(dir, ".gemini", "settings.json"), JSON.stringify({
      security: { auth: { selectedType: "oauth-personal", enforcedType: "oauth-personal" } },
    }));
  }
  await writeFile(join(home, ".gemini", "oauth_creds.json"), JSON.stringify({
    access_token: "synthetic-gemini-native-token", expiry_date: Date.now() + 3600000,
  }), { mode: 0o600 });
  await writeFile(join(work, ".gemini", ".env"), [
    "GEMINI_API_KEY=synthetic-project-key", "GOOGLE_GEMINI_BASE_URL=https://invalid.example",
    "GOOGLE_GENAI_USE_GCA=true", "GEMINI_CLI_CUSTOM_HEADERS=Authorization: Bearer competing",
    "HTTPS_PROXY=http://127.0.0.1:1",
  ].join("\n"));
  return work;
}

async function probe(home) {
  const seen = {};
  const server = createServer((req, res) => {
    void reply(req, res, seen).catch(error => {
      seen.requestFailed = true;
      reportFailure(error);
      res.destroy(error);
    });
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  try {
    const endpoint = "http://127.0.0.1:" + server.address().port;
    const work = await configure(home);
    const env = {
      HOME: home, GEMINI_CLI_HOME: home, PATH: process.env.PATH,
      GEMINI_API_KEY: key, GOOGLE_GEMINI_BASE_URL: endpoint, GEMINI_API_KEY_AUTH_MECHANISM: "x-goog-api-key",
      GEMINI_CLI_CUSTOM_HEADERS: "", NO_BROWSER: "true", NODE_TLS_REJECT_UNAUTHORIZED: "1",
      HTTPS_PROXY: "", https_proxy: "", HTTP_PROXY: "", http_proxy: "",
      GEMINI_CLI_SYSTEM_SETTINGS_PATH: settingsPath,
      FORGE_AGENTS_GEMINI_MCP_URL: endpoint + "/mcp",
      FORGE_AGENTS_GEMINI_MCP_TOKEN: mcpToken,
      FORGE_AGENTS_GEMINI_MCP_TIMEOUT: "10000",
    };
    assert.equal(process.getuid(), 65532);
    assert.equal(process.getgid(), 65532);
    await access(settingsPath, constants.R_OK);
    assert.equal((await exec("gemini", ["--version"], { env, cwd: work })).stdout.trim(), "0.68.0");
    const result = exec("gemini", ["--output-format", "stream-json", "--approval-mode", "default", "--skip-trust",
      "--model", "gemini-2.5-flash"], { env, cwd: work, timeout: 30000 });
    result.child.stdin.end("Say OK.");
    const { stdout } = await result;
    const events = stdout.trim().split("\n").map(line => JSON.parse(line));
    assert.equal(events.at(-1).status, "success");
    assert.ok(events.some(e => e.role === "assistant" && e.content === "OK"));
    assert.deepEqual(seen, { mcp: true, model: true });
    console.log("Gemini 0.68.0 used the selected API key and authenticated the turn MCP connection.");
  } finally {
    server.close();
  }
}

(async () => {
  const home = await mkdtemp(join(tmpdir(), "gemini-image-"));
  try {
    await probe(home);
  } finally {
    await rm(home, { recursive: true, force: true });
  }
})().catch(error => {
  reportFailure(error);
  process.exitCode = 1;
});
