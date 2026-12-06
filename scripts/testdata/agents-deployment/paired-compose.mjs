import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { chmodSync, mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const {
  AGENTS_VOLUME_TEST_DIR: work,
  AGENTS_VOLUME_TEST_PROJECT: project,
  AGENTS_VOLUME_TEST_IMAGE: agentsImage,
  SINTER_HOSTNAME_PRIMARY: host,
} = process.env;
const fixtures = fileURLToPath(new URL(".", import.meta.url));
const production = fileURLToPath(new URL("../../../deploy/prod/compose.yaml", import.meta.url));

function docker(args, options = {}) {
  const result = execFileSync("docker", args, {
    encoding: "utf8", timeout: 60_000, maxBuffer: 8 << 20, stdio: ["ignore", "pipe", "pipe"], ...options,
  });
  return result.trim();
}

export function central(...args) {
  return docker(["compose", "-p", project, "--env-file", join(work, "env"),
    "-f", production, "-f", join(fixtures, "compose.yaml"), ...args]);
}

export function withVolumes(container, code, ...args) {
  return docker(["run", "--rm", "--pull", "never", "--network", "none",
    "--volumes-from", container + ":ro", "--entrypoint", "node", agentsImage, "-e", code, ...args]);
}

export function expireEnrollment(machineId) {
  docker(["run", "--rm", "--pull", "never", "--network", "none",
    "--volumes-from", central("ps", "-q", "chat"), "--entrypoint", "node", agentsImage, "-e", `
    const { DatabaseSync } = require("node:sqlite");
    const db = new DatabaseSync("/chat-data/machines.db");
    db.exec("PRAGMA busy_timeout=5000");
    const result = db.prepare("UPDATE machines SET expires = 1 WHERE id = ? AND expires > unixepoch()")
      .run(process.argv[1]);
    if (result.changes !== 1) process.exitCode = 1;
    db.close();
  `, machineId]);
}

// Keep the generated files intact. Inject local images and the test network
// at the Docker CLI boundary, and answer Bash's hidden prompt on a PTY.
export class WorkerProject {
  constructor({ machineId, instructions }) {
    assert.match(machineId, /^[0-9a-f]{32}$/);
    this.id = machineId;
    this.name = "sinterguild-" + machineId;
    this.dir = join(work, machineId);
    this.nginx = central("ps", "-q", "nginx");
    this.env = {
      ...process.env,
      PAIRED_FIXTURE_NETWORK: this.name,
      PAIRED_FIXTURE_OVERRIDE: join(fixtures, "worker.compose.yaml"),
      PAIRED_FIXTURE_DOCKER: execFileSync("sh", ["-c", "command -v docker"], { encoding: "utf8" }).trim(),
    };
    mkdirSync(this.dir, { mode: 0o700 });
    const approval = join(this.dir, "approval");
    mkdirSync(approval);
    chmodSync(approval, 0o755);
    const marker = join(approval, "machine");
    writeFileSync(marker, machineId);
    chmodSync(marker, 0o644);
    writeFileSync(join(this.dir, "compose.yaml"), instructions.compose);
    writeFileSync(join(this.dir, "pair.sh"), instructions.commands);
    writeFileSync(join(this.dir, "docker"), `#!/usr/bin/env bash
set -eu
[[ $1 == compose && $2 == -p && $4 == -f && $5 == compose.yaml ]]
# The entry point has already verified that every substitute image is local.
if [[ $6 == pull ]]; then exit 0; fi
exec "$PAIRED_FIXTURE_DOCKER" "$1" "$2" "$3" "$4" "$5" -f "$PAIRED_FIXTURE_OVERRIDE" "\${@:6}"
`, { mode: 0o700 });
  }

  compose(...args) {
    return docker(["compose", "-p", this.name, "-f", "compose.yaml",
      "-f", this.env.PAIRED_FIXTURE_OVERRIDE, ...args], { cwd: this.dir, env: this.env });
  }

  async pair(code, checkRedaction) {
    docker(["network", "create", "--internal", this.name]);
    this.active = true;
    docker(["network", "connect", "--alias", host, this.name, this.nginx]);
    const env = { ...this.env, PATH: this.dir + ":" + process.env.PATH };
    const child = spawn("timeout", ["90s", "script", "-qec", "bash pair.sh", "/dev/null"], {
      cwd: this.dir, env, stdio: ["pipe", "pipe", "pipe"],
    });
    let output = "";
    let prompted = false;
    child.stdin.on("error", () => {}); // The process status reports an early exit.
    child.stderr.on("data", chunk => { output += chunk; });
    child.stdout.on("data", chunk => {
      output += chunk;
      if (!prompted && output.includes("Paste the enrollment code and press Enter:")) {
        prompted = true;
        child.stdin.end(code + "\n");
      }
    });
    const status = await new Promise((resolve, reject) => {
      child.once("error", reject);
      child.once("close", resolve);
    });
    checkRedaction(output, "terminal output");
    assert(prompted && status === 0, "Generated setup commands did not complete (exit " + status + ")");
    this.assertNoPublishedPorts();
  }

  approve() {
    writeFileSync(join(this.dir, "approval", "complete"), "");
  }

  assertNoPublishedPorts() {
    const containers = this.compose("ps", "-q").split("\n");
    assert.equal(containers.length, 3, "All three generated services must be running");
    const bindings = JSON.parse(docker(["inspect", ...containers]));
    for (const { HostConfig, State } of bindings) {
      assert(State.Running && !Object.keys(HostConfig.PortBindings ?? {}).length, "Worker services must run without published ports");
    }
  }

  logs() {
    return this.compose("logs", "--no-color");
  }

  down({ volumes = false } = {}) {
    this.compose("down", ...(volumes ? ["--volumes"] : []));
  }

  cleanup() {
    if (!this.active) return;
    try {
      this.down({ volumes: true });
    } finally {
      try {
        docker(["network", "disconnect", this.name, this.nginx]);
      } finally {
        docker(["network", "rm", this.name]);
      }
    }
  }
}
