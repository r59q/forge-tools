// Run with the service image's default user and --network none.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const { mkdtempSync, rmSync } = require("node:fs");
const { tmpdir } = require("node:os");
const { join } = require("node:path");

assert.equal(process.getuid(), 65532);
assert.equal(process.getgid(), 65532);

const home = mkdtempSync(join(tmpdir(), "agy-image-"));
try {
  const options = { cwd: home, env: { HOME: home, PATH: process.env.PATH }, encoding: "utf8", timeout: 10000 };
  assert.equal(execFileSync("agy", ["--version"], options).trim(), "1.5.31");
  const help = execFileSync("agy", ["--help"], options);
  assert.match(help, /^\s*--print[ \t]+Run a single prompt non-interactively/m);
  assert.match(help, /^\s*--output-format[ \t]+[^\n]*\bstream-json\b/m);
} finally {
  rmSync(home, { recursive: true, force: true });
}
