const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const { writeFileSync } = require("node:fs");
const { createServer } = require("node:http");
const { gunzipSync } = require("node:zlib");

const repository = "/tmp/paired-git";
const credential = "volume-test-forge-credential";
const gitAuthorization = "Basic " + Buffer.from("x-access-token:" + credential).toString("base64");
const gitPath = "/owner/repo.git";

function git(...args) {
  return execFileSync("git", args, {
    env: { ...process.env, GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: "/dev/null" },
    stdio: ["ignore", "pipe", "ignore"],
  }).toString().trim();
}

function serve() {
  git("init", "--initial-branch=main", repository);
  writeFileSync(repository + "/fixture.txt", "paired deployment fixture\n");
  git("-C", repository, "add", "fixture.txt");
  git("-C", repository, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
    "commit", "-m", "Fixture");
  createServer((req, res) => {
    console.log(req.method, req.url);
    void respond(req, res).catch(() => res.writeHead(500).end());
  }).listen(8080);
}

async function respond(req, res) {
  const auth = req.headers.authorization;
  if (req.method === "GET" && req.url === "/api/v3/user" && auth === "Bearer " + credential) {
    return res.writeHead(200, { "Content-Type": "application/json" }).end('{"id":1,"login":"fixture"}');
  }
  if (auth !== gitAuthorization) return res.writeHead(401).end();

  // Serve a tiny read-only smart HTTP repository using Git's upload-pack.
  if (req.method === "GET" && req.url === gitPath + "/info/refs?service=git-upload-pack") {
    const refs = execFileSync("git", ["upload-pack", "--stateless-rpc", "--advertise-refs", repository]);
    return res.writeHead(200, { "Content-Type": "application/x-git-upload-pack-advertisement" })
      .end(Buffer.concat([Buffer.from("001e# service=git-upload-pack\n0000"), refs]));
  }
  if (req.method === "POST" && req.url === gitPath + "/git-upload-pack") {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const body = Buffer.concat(chunks);
    const input = req.headers["content-encoding"] === "gzip" ? gunzipSync(body) : body;
    const pack = execFileSync("git", ["upload-pack", "--stateless-rpc", repository], { input });
    return res.writeHead(200, { "Content-Type": "application/x-git-upload-pack-result" }).end(pack);
  }
  res.writeHead(404).end();
}

async function create(path, body) {
  const reply = await fetch("http://broker:8080/v1/" + path, {
    method: "POST",
    headers: {
      Authorization: "Bearer " + process.env.FORGE_BROKER_ADMIN_TOKEN,
      "Content-Type": "application/json",
    },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(5_000),
  });
  assert.equal(reply.status, 200, "Seed broker " + path);
  return reply.json();
}

async function seed() {
  const { id: forgeId } = await create("forges", {
    kind: "github", baseUrl: "http://git:8080/api/v3", gitBaseUrl: "http://git:8080",
  });
  const first = await create("connections", { forgeId, credential, name: "First worker" });
  const second = await create("connections", { forgeId, credential, name: "Second worker" });
  console.log(JSON.stringify({ first: first.id, second: second.id, revision: git("-C", repository, "rev-parse", "HEAD") }));
}

if (process.argv[2] === "seed") {
  seed().catch(error => {
    console.error(error.message);
    process.exitCode = 1;
  });
} else {
  serve();
}
