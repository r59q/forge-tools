// Run with the service image's default user and --network none.
const assert = require("node:assert/strict");
const { execFile } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs/promises");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { promisify } = require("node:util");

const exec = promisify(execFile);
const key = "sk-ant-synthetic-image-key";
const access = "sk-ant-oat01-synthetic-image-login";
const accountArgs = ["--setting-sources", "", "--settings", '{"forceLoginMethod":"claudeai"}'];

async function status(env) {
  try {
    const { stdout } = await exec("claude", [...accountArgs, "auth", "status", "--json"], { env });
    return JSON.parse(stdout).authMethod;
  } catch (error) {
    assert.equal(error.code, 1);
    return JSON.parse(error.stdout).authMethod;
  }
}

function reply(res) {
  const usage = { input_tokens: 1, output_tokens: 1 };
  const events = [
    { type: "message_start", message: { id: "msg_probe", type: "message", role: "assistant", content: [], model: "claude-sonnet-4-6", usage } },
    { type: "content_block_start", index: 0, content_block: { type: "text", text: "" } },
    { type: "content_block_delta", index: 0, delta: { type: "text_delta", text: "OK" } },
    { type: "content_block_stop", index: 0 },
    { type: "message_delta", delta: { stop_reason: "end_turn", stop_sequence: null }, usage },
    { type: "message_stop" },
  ];
  res.writeHead(200, { "content-type": "text/event-stream" });
  for (const event of events) res.write("event: " + event.type + "\ndata: " + JSON.stringify(event) + "\n\n");
  res.end();
}

async function turn(env, args, expected) {
  let selected = false;
  const server = http.createServer((req, res) => {
    if (req.url.split("?")[0] === "/v1/messages") {
      const match = expected === "key"
        ? req.headers["x-api-key"] === key && !req.headers.authorization
        : req.headers.authorization === "Bearer " + access && !req.headers["x-api-key"];
      assert.ok(match, "unexpected Messages billing source");
      selected = true;
      return reply(res);
    }
    res.writeHead(401, { "content-type": "application/json" });
    res.end(JSON.stringify({ type: "error", error: { type: "authentication_error", message: "fixture rejection" } }));
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  try {
    const result = exec("claude", [...args, "-p", "--output-format", "stream-json", "--verbose",
      "--permission-mode", "manual", "--permission-prompts", "none"], {
      env: { ...env, ANTHROPIC_BASE_URL: "http://127.0.0.1:" + server.address().port },
      timeout: 30000,
    });
    result.child.stdin.end("Say OK.");
    const { stdout } = await result;
    const last = JSON.parse(stdout.trim().split("\n").at(-1));
    assert.equal(last.type, "result");
    assert.equal(last.result, "OK");
    assert.ok(selected, "Claude must send the selected credential to Messages");
  } finally {
    server.close();
  }
}

async function probe(home) {
  const workspace = path.join(home, "work");
  const projectSettings = path.join(workspace, ".claude");
  await fs.mkdir(projectSettings, { recursive: true });
  await fs.writeFile(path.join(projectSettings, "settings.json"), JSON.stringify({
    env: { ANTHROPIC_API_KEY: "synthetic-project-key" },
  }));
  process.chdir(workspace);
  const config = path.join(home, "profile");
  await fs.mkdir(config, { mode: 0o700 });
  const env = { HOME: home, PATH: process.env.PATH, CLAUDE_CONFIG_DIR: config, CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: "1" };
  assert.equal(process.getuid(), 65532);
  assert.equal(process.getgid(), 65532);
  assert.equal((await exec("claude", ["--version"], { env })).stdout.trim(), "2.1.326 (Claude Code)");
  assert.match((await exec("claude", ["auth", "login", "--help"], { env })).stdout, /--claudeai/);
  assert.equal(await status(env), "none");
  assert.equal(await status({ ...env, ANTHROPIC_API_KEY: key }), "api_key");

  // Model native cached login using invented values in this disposable image only.
  const claudeAiOauth = { accessToken: access, refreshToken: "sk-ant-ort01-synthetic-image-login",
    expiresAt: Date.now() + 3600000, scopes: ["user:inference", "user:profile"], subscriptionType: "pro" };
  await fs.writeFile(path.join(config, ".credentials.json"), JSON.stringify({ claudeAiOauth }), { mode: 0o600 });
  assert.equal(await status(env), "claude.ai");
  await turn({ ...env, ANTHROPIC_API_KEY: key }, ["--setting-sources", "", "--bare"], "key");
  await turn(env, accountArgs, "account");
}

(async () => {
  const home = await fs.mkdtemp(path.join(os.tmpdir(), "claude-image-"));
  try {
    await probe(home);
    console.log("Claude 2.1.326 verified native status and both Messages billing sources.");
  } finally {
    await fs.rm(home, { recursive: true, force: true });
  }
})().catch(error => {
  console.error(error.message);
  process.exitCode = 1;
});
