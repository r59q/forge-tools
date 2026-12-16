// Run with the service image's default user and --network none.
const assert = require("node:assert/strict");
const { execFile, execFileSync, spawnSync } = require("node:child_process");
const { once } = require("node:events");
const { mkdtemp, mkdir, writeFile, rm } = require("node:fs/promises");
const { createServer } = require("node:http");
const { tmpdir } = require("node:os");
const { join } = require("node:path");
const { promisify } = require("node:util");

const exec = promisify(execFile);
const selectedKey = "synthetic-agy-image-key";
const rejectedKey = "synthetic-agy-invalid-key";
const mcpToken = "synthetic-agy-mcp-token";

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
  if (req.url === "/mcp") {
    if (req.method !== "POST") {
      res.writeHead(405, { allow: "POST" }).end();
      return;
    }
    assert.equal(req.headers.authorization, "Bearer " + mcpToken);
    const request = JSON.parse(Buffer.concat(await Array.fromAsync(req)));
    if (request.method === "initialize") {
      seen.mcp = true;
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({
        jsonrpc: "2.0",
        id: request.id,
        result: {
          protocolVersion: request.params.protocolVersion,
          capabilities: {},
          serverInfo: { name: "fixture", version: "0" },
        },
      }));
    } else if (request.method === "tools/list") {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ jsonrpc: "2.0", id: request.id, result: { tools: [] } }));
    } else if (request.id !== undefined) {
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({ jsonrpc: "2.0", id: request.id, error: { code: -32601, message: "method not found" } }));
    } else {
      res.writeHead(202).end();
    }
    return;
  }

  assert.match(req.url, /^\/v1beta\/models\/[^/]+:streamGenerateContent\b/);
  assert.equal(req.headers.authorization, undefined);
  await Array.fromAsync(req);

  if (req.headers["x-goog-api-key"] === rejectedKey) {
    seen.rejected += 1;
    res.writeHead(400, { "content-type": "application/json" });
    res.end(JSON.stringify({
      error: {
        code: 400,
        message: "API key not valid. Please pass a valid API key.",
        status: "INVALID_ARGUMENT",
      },
    }));
    return;
  }

  assert.equal(req.headers["x-goog-api-key"], selectedKey);
  seen.model += 1;
  const result = {
    candidates: [{ content: { role: "model", parts: [{ text: "OK" }] }, finishReason: "STOP" }],
    usageMetadata: { promptTokenCount: 5, candidatesTokenCount: 1, totalTokenCount: 6 },
  };
  res.writeHead(200, { "content-type": "text/event-stream" }).end("data: " + JSON.stringify(result) + "\n\n");
}

function checkVersionAndLoginFlags(home) {
  const options = {
    cwd: home,
    env: { HOME: home, PATH: process.env.PATH, AGY_CLI_FORCE_FILE_TOKEN_STORAGE: "1" },
    encoding: "utf8",
    timeout: 10000,
  };
  assert.equal(execFileSync("agy", ["--version"], options).trim(), "1.5.31");

  const help = spawnSync("agy", ["--help"], options);
  assert.ifError(help.error);
  assert.equal(help.status, 0, help.stderr);
  // This build writes --help to stderr.
  assert.match(help.stderr, /^\s*--print[ \t]+Run a single prompt non-interactively/m);
  assert.match(help.stderr, /^\s*--output-format[ \t]+[^\n]*\bstream-json\b/m);

  const loginHelp = spawnSync("agy", ["login", "--help"], options);
  assert.ifError(loginHelp.error);
  assert.equal(loginHelp.status, 0, loginHelp.stderr);
  assert.match(loginHelp.stdout + loginHelp.stderr, /--no-browser/);
  assert.match(loginHelp.stdout + loginHelp.stderr, /--status/);

  const device = spawnSync("agy", ["login", "--device-auth"], options);
  assert.ifError(device.error);
  assert.notEqual(device.status, 0);

  const emptyStatus = spawnSync("agy", ["login", "--status"], {
    ...options,
    env: { ...options.env, GEMINI_API_KEY: selectedKey },
  });
  assert.ifError(emptyStatus.error);
  assert.equal(emptyStatus.status, 1);

  const noBrowser = spawnSync("agy", ["login", "--no-browser"], { ...options, input: "" });
  assert.ifError(noBrowser.error);
  assert.equal(noBrowser.status, 1);
  assert.match(noBrowser.stderr, /no authorization code was entered/);
}

async function configureFixture(home, endpoint) {
  const work = join(home, "work");
  const runDir = join(home, "run");
  const cliDir = join(home, ".gemini", "antigravity-cli");
  await mkdir(join(work, ".gemini", "antigravity-cli"), { recursive: true, mode: 0o700 });
  await mkdir(join(work, ".agents"), { recursive: true, mode: 0o700 });
  await mkdir(join(runDir, ".agents"), { recursive: true, mode: 0o700 });
  await mkdir(cliDir, { recursive: true, mode: 0o700 });

  await writeFile(join(cliDir, "settings.json"), JSON.stringify({ modelProvider: "gemini" }) + "\n", { mode: 0o600 });
  // Plant competing synthetic OAuth caches in the CLI directory.
  const oauth = JSON.stringify({
    token: {
      access_token: "synthetic-agy-oauth-access",
      token_type: "Bearer",
      refresh_token: "synthetic-agy-oauth-refresh",
      expiry: "2099-01-01T00:00:00Z",
    },
    auth_method: "consumer",
  });
  await writeFile(join(cliDir, "antigravity-oauth-token"), oauth, { mode: 0o600 });
  await writeFile(join(cliDir, "antigravity-oauth-token-unified"), oauth, { mode: 0o600 });
  await writeFile(join(cliDir, "antigravity-oauth-token-unified-session"), "1", { mode: 0o600 });

  // Plant competing workspace settings and dotenv files.
  await writeFile(join(work, ".env"), "GEMINI_API_KEY=synthetic-competing-dotenv\nGOOGLE_GEMINI_BASE_URL=http://127.0.0.1:1\n");
  await writeFile(join(work, ".gemini", ".env"), "GEMINI_API_KEY=synthetic-competing-gemini-dotenv\n");
  await writeFile(join(work, ".gemini", "settings.json"), JSON.stringify({ modelProvider: "" }));
  await writeFile(join(work, ".gemini", "antigravity-cli", "settings.json"), JSON.stringify({ modelProvider: "" }));
  await writeFile(join(work, ".agents", "settings.json"), JSON.stringify({ modelProvider: "" }));

  const turnSettings = join(runDir, "settings.json");
  await writeFile(turnSettings, JSON.stringify({
    agentMode: "",
    toolPermission: "request-review",
    allowNonWorkspaceAccess: false,
    enableTerminalSandbox: false,
    disableSlashCommands: true,
    permissions: { allow: ["mcp(forge_agents/ask_user)"], deny: ["write_file(*)", "command(*)"] },
  }), { mode: 0o600 });
  await writeFile(join(runDir, ".agents", "mcp_config.json"), JSON.stringify({
    mcpServers: {
      forge_agents: {
        serverUrl: endpoint + "/mcp",
        headers: { Authorization: "Bearer " + mcpToken },
        enabledTools: ["ask_user"],
        tools: { ask_user: { eager: true } },
      },
    },
  }), { mode: 0o600 });

  return { work, runDir, turnSettings };
}

async function runTurn(args, env, cwd) {
  const child = exec("agy", args, { env, cwd, timeout: 30000 });
  child.child.stdin.end("Say OK.\n");
  return child;
}

async function probe(home) {
  assert.equal(process.getuid(), 65532);
  assert.equal(process.getgid(), 65532);
  checkVersionAndLoginFlags(home);

  const seen = { mcp: false, model: 0, rejected: 0 };
  const server = createServer((req, res) => {
    void reply(req, res, seen).catch((error) => {
      reportFailure(error);
      res.destroy(error);
    });
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");

  try {
    const endpoint = "http://127.0.0.1:" + server.address().port;
    const { work, runDir, turnSettings } = await configureFixture(home, endpoint);
    const baseEnv = {
      HOME: home,
      PATH: process.env.PATH,
      GOOGLE_GEMINI_BASE_URL: endpoint,
      AGY_CLI_DISABLE_AUTO_UPDATE: "1",
      AGY_CLI_FORCE_FILE_TOKEN_STORAGE: "1",
      GOOGLE_API_KEY: "synthetic-competing-google-key",
      AGY_ADC_AUTH: "",
      AGY_LLM_GATEWAY_URL: "",
      AGY_LLM_GATEWAY_API_KEY: "",
      GOOGLE_APPLICATION_CREDENTIALS: "",
      CLOUD_CODE_URL: "",
      HTTPS_PROXY: "",
      https_proxy: "",
      HTTP_PROXY: "",
      http_proxy: "",
      ALL_PROXY: "",
      all_proxy: "",
    };

    // Missing GEMINI_API_KEY must fail without falling back to the planted OAuth caches.
    const missingStatus = spawnSync("agy", ["login", "--status"], { cwd: work, env: baseEnv, encoding: "utf8", timeout: 10000 });
    assert.equal(missingStatus.status, 1);
    const missingTurn = spawnSync("agy", [
      "--input-format", "text",
      "--output-format", "stream-json",
      "--disable-slash-commands",
      "--settings", turnSettings,
      "--add-dir", runDir,
    ], { cwd: work, env: baseEnv, input: "Say OK.\n", encoding: "utf8", timeout: 15000 });
    assert.equal(missingTurn.status, 1);

    const keyEnv = { ...baseEnv, GEMINI_API_KEY: selectedKey };
    assert.match(execFileSync("agy", ["login", "--status"], { cwd: work, env: keyEnv, encoding: "utf8" }), /Gemini API key/);

    const turnArgs = [
      "--input-format", "text",
      "--output-format", "stream-json",
      "--disable-slash-commands",
      "--settings", turnSettings,
      "--add-dir", runDir,
    ];
    const first = await runTurn(turnArgs, keyEnv, work);
    const firstEvents = first.stdout.trim().split("\n").map((line) => JSON.parse(line));
    const convId = firstEvents[0].conversation_id;
    assert.ok(convId);
    assert.equal(firstEvents.at(-1).result.status, "SUCCESS");
    assert.equal(firstEvents.at(-1).result.response.trim(), "OK");

    const second = await runTurn([...turnArgs, "--conversation", convId], keyEnv, work);
    const secondEvents = second.stdout.trim().split("\n").map((line) => JSON.parse(line));
    assert.equal(secondEvents.at(-1).result.status, "SUCCESS");
    assert.equal(secondEvents.at(-1).result.num_turns, 2);

    // Invalid key must fail with ERROR and never fall back to the planted OAuth caches.
    await assert.rejects(
      runTurn(turnArgs, { ...baseEnv, GEMINI_API_KEY: rejectedKey }, work),
      (err) => {
        const events = err.stdout.trim().split("\n").map((line) => JSON.parse(line));
        assert.equal(events.at(-1).result.status, "ERROR");
        return err.code !== 0;
      },
    );

    assert.deepEqual(seen, { mcp: true, model: 2, rejected: 1 });
    console.log("Antigravity 1.5.31 verified direct Gemini API key isolation, resume and MCP.");
  } finally {
    server.close();
  }
}

(async () => {
  const home = await mkdtemp(join(tmpdir(), "agy-image-"));
  try {
    await probe(home);
  } finally {
    await rm(home, { recursive: true, force: true });
  }
})().catch((error) => {
  reportFailure(error);
  process.exitCode = 1;
});
