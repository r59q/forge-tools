#!/usr/bin/env node
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const { randomUUID } = require("node:crypto");
const { existsSync, readFileSync, writeFileSync } = require("node:fs");
const { setTimeout: delay } = require("node:timers/promises");

const args = process.argv.slice(2);
const { HOME: home, CODEX_HOME: codexHome } = process.env;
const machine = readFileSync("/fixture/approval/machine", "utf8").trim();
const sessionFile = ".paired-fixture-session";
const authFile = home + "/auth.json";
const secret = "synthetic-native-paired-" + machine;
const deviceCode = "PAIR-CODE";

async function login() {
  if (args.includes("--help")) return console.log("    --device-auth");
  if (args.includes("status")) {
    if (existsSync(authFile)) return console.error("Logged in using ChatGPT");
    process.exitCode = 1;
    return;
  }
  assert(args.includes("--device-auth"));
  console.log("https://auth.openai.com/codex/device\n2. Enter this one-time code (expires in 15 minutes)\n" + deviceCode);
  while (!existsSync("/fixture/approval/complete")) await delay(50);
  writeFileSync(authFile, JSON.stringify({
    auth_mode: "chatgpt",
    fixture_profile_id: randomUUID(),
    tokens: { access_token: secret, refresh_token: secret + "-refresh", id_token: secret + "-id" },
  }), { mode: 0o600 });
}

async function ask(question) {
  const url = args.find(arg => arg.startsWith("mcp_servers.forge-agents.url="));
  const reply = await fetch(JSON.parse(url.slice(url.indexOf("=") + 1)), {
    method: "POST",
    headers: {
      Authorization: "Bearer " + process.env.FORGE_AGENTS_MCP_TOKEN,
      "Content-Type": "application/json",
    },
    body: JSON.stringify({
      jsonrpc: "2.0", id: 1, method: "tools/call",
      params: { name: "ask_user", arguments: { question } },
    }),
    signal: AbortSignal.timeout(25_000),
  });
  assert.equal(reply.status, 200);
  const { result } = await reply.json();
  assert(result && !result.isError);
  return result.content[0].text;
}

function emit(type, fields = {}) {
  console.log(JSON.stringify({ type, ...fields }));
}

async function turn() {
  const exec = args.indexOf("exec");
  assert(exec >= 0);
  assert(home.includes("/credentials/") && home.includes("/account-"));
  const auth = JSON.parse(readFileSync(authFile));
  assert(auth.tokens.access_token === secret && auth.fixture_profile_id);
  assert.equal(readFileSync("fixture.txt", "utf8"), "paired deployment fixture\n");
  const prompt = readFileSync(0, "utf8").trim();
  const resume = args[exec + 1] === "resume";
  const session = resume ? readFileSync(sessionFile, "utf8") : randomUUID();
  if (resume) assert(args.includes(session));
  else writeFileSync(sessionFile, session, { flag: "wx" });

  emit("thread.started", { thread_id: session });
  emit("turn.started");
  const answer = await ask("Confirm " + prompt);
  const revision = execFileSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).trim();
  const details = { prompt, answer, machine, session, resume, revision, cwd: process.cwd(), profile: auth.fixture_profile_id };
  console.error(secret);
  emit("item.completed", {
    item: { id: "reply", type: "agent_message", text: JSON.stringify(details) + " " + secret },
  });
  emit("turn.completed", { usage: { input_tokens: 1, output_tokens: 1 } });
}

async function main() {
  assert(home === codexHome && machine);
  if (args.includes("login")) await login();
  else await turn();
}
main().catch(() => {
  console.error("Paired Codex fixture failed");
  process.exitCode = 1;
});
