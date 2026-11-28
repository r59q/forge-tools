import assert from "node:assert/strict"
import { spawnSync } from "node:child_process"
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import test from "node:test"

const workflows = new URL("../../.github/workflows/", import.meta.url)
const deploy = readFileSync(new URL("deploy-prod.yml", workflows), "utf8")

test("production images and trigger list cover every image publisher", () => {
  const publishers = readdirSync(workflows).filter(file => file.endsWith(".yml"))
    .map(file => readFileSync(new URL(file, workflows), "utf8"))
    .filter(workflow => /^      push: true$/m.test(workflow))
  const workflowsExpected = publishers.map(workflow => workflow.match(/^name: (.*)$/m)[1])
  const imagesExpected = publishers.map(workflow => workflow.match(/^      image: (.*)$/m)[1])
  const compose = readFileSync(new URL("./compose.yaml", import.meta.url), "utf8")
  const triggers = [...deploy.matchAll(/^      - ([\w-]+)$/gm)].map(match => match[1])
  const images = [...compose.matchAll(/^    image: ghcr\.io\/r59q\/([\w-]+):latest$/gm)].map(match => match[1])
  assert.deepEqual(triggers.sort(), workflowsExpected.sort())
  assert.deepEqual(images.sort(), imagesExpected.sort())
})

function page(job, step, name = "Confirm production image push") {
  return { jobs: [{ conclusion: job, steps: [{ name, conclusion: step }] }] }
}

test("requires successful push confirmation from the completed attempt", t => {
  const script = deploy.match(/^        run: \|\n((?: {10}.*\n)+)/m)[1].replace(/^ {10}/gm, "")
  const directory = mkdtempSync(join(tmpdir(), "forge-publication-test-"))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const output = join(directory, "output")
  writeFileSync(join(directory, "gh"), `#!/usr/bin/env bash
[[ "$*" == 'api --paginate repos/r59q/forge-tools/actions/runs/42/attempts/2/jobs' ]] || exit 2
[[ -n $JOBS ]] || exit 1
printf '%s\n' "$JOBS"
`, { mode: 0o700 })
  const invoke = (...pages) => {
    writeFileSync(output, "")
    return spawnSync("bash", ["-e", "-c", script], {
      env: {
        ...process.env, PATH: `${directory}:${process.env.PATH}`,
        GITHUB_REPOSITORY: "r59q/forge-tools", GITHUB_OUTPUT: output, RUN_ID: "42", ATTEMPT: "2",
        JOBS: pages.map(record => JSON.stringify(record)).join("\n"),
      },
      encoding: "utf8",
    })
  }
  for (const [expected, pages] of [
    [true, [{ jobs: [] }, page("success", "success")]],
    [false, [page("success", "skipped")]],
    [false, [page("success", "failure")]],
    [false, [page("failure", "success")]],
    [false, [page("success", "success", "Build without pushing")]],
  ]) {
    assert.equal(invoke(...pages).status, 0)
    assert.equal(readFileSync(output, "utf8"), `published=${expected}\n`)
  }
  assert.notEqual(invoke().status, 0)
  assert.equal(readFileSync(output, "utf8"), "")
})
